package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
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
	"regexp"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

const defaultPluginCatalogURL = "https://api.nex.xnure.com/v1/plugins"

type pluginCatalogItem struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Version          string   `json:"version"`
	Description      string   `json:"description"`
	Icon             string   `json:"icon,omitempty"`
	Runtime          string   `json:"runtime"`
	Targets          []string `json:"targets,omitempty"`
	Provides         []string `json:"provides,omitempty"`
	Permissions      []string `json:"permissions,omitempty"`
	Provider         any      `json:"provider,omitempty"`
	Workflows        []any    `json:"workflows,omitempty"`
	Skills           []any    `json:"skills,omitempty"`
	UI               any      `json:"ui,omitempty"`
	Filename         string   `json:"filename,omitempty"`
	DownloadURL      string   `json:"download_url"`
	SHA256           string   `json:"sha256,omitempty"`
	Official         bool     `json:"official"`
	Author           string   `json:"author,omitempty"`
	SourceID         string   `json:"source_id,omitempty"`
	SourceName       string   `json:"source_name,omitempty"`
	SourceURL        string   `json:"source_url,omitempty"`
	Installed        bool     `json:"installed"`
	InstalledVersion string   `json:"installed_version,omitempty"`
	UpdateAvailable  bool     `json:"update_available"`
}

type pluginCatalogResponse struct {
	Official   []pluginCatalogItem         `json:"official"`
	Community  []pluginCatalogItem         `json:"community"`
	UpdatedAt  int64                       `json:"updated_at"`
	SourceURL  string                      `json:"source_url"`
	Sources    []pluginCatalogSourceStatus `json:"sources,omitempty"`
	FromCache  bool                        `json:"from_cache"`
	HasUpdates bool                        `json:"has_updates"`
	Error      string                      `json:"error,omitempty"`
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
	q := r.URL.Query()
	forceRefresh := q.Get("refresh") == "1" || strings.EqualFold(q.Get("refresh"), "true") || q.Get("force") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	respPayload := s.loadMergedPluginCatalog(ctx, forceRefresh)
	writeJSON(w, http.StatusOK, respPayload)
}

func (s *Server) handleAppPluginCatalogSources(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		sources := s.resolvePluginCatalogSources(ctx)
		writeJSON(w, http.StatusOK, map[string]any{
			"sources": s.buildSourceStatuses(sources),
		})

	case http.MethodPost:
		var body struct {
			Name    string `json:"name"`
			URL     string `json:"url"`
			Enabled *bool  `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		normURL, err := normalizeCatalogSourceURL(body.URL)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		sources := s.resolvePluginCatalogSources(ctx)
		for _, existing := range sources {
			if existing.URL == normURL {
				writeErr(w, http.StatusConflict, errors.New("catalog source url already exists"))
				return
			}
		}
		enabled := true
		if body.Enabled != nil {
			enabled = *body.Enabled
		}
		name := strings.TrimSpace(body.Name)
		if name == "" {
			name = defaultSourceNameForURL(normURL, false)
		}
		sum := sha256.Sum256([]byte(normURL))
		newSrc := store.PluginCatalogSource{
			ID:        "src-" + hex.EncodeToString(sum[:6]),
			Name:      name,
			URL:       normURL,
			Enabled:   enabled,
			Builtin:   false,
			CreatedAt: time.Now().UnixMilli(),
		}
		sources = append(sources, newSrc)
		if err := s.store.SavePluginCatalogSources(ctx, sources); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if newSrc.Enabled {
			fetchCtx, cancel := context.WithTimeout(ctx, pluginCatalogFetchTimeout)
			_, _, _ = s.fetchCatalogSourceConditional(fetchCtx, newSrc)
			cancel()
		}
		statuses := s.buildSourceStatuses(sources)
		var createdStatus *pluginCatalogSourceStatus
		for i := range statuses {
			if statuses[i].ID == newSrc.ID {
				createdStatus = &statuses[i]
				break
			}
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"source":  createdStatus,
			"sources": statuses,
		})

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAppPluginCatalogSourceSubroutes(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/app-plugins/catalog/sources/")
	id = strings.Trim(id, "/")
	if id == "" || strings.Contains(id, "/") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	ctx := r.Context()
	sources := s.resolvePluginCatalogSources(ctx)
	idx := -1
	for i := range sources {
		if sources[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		writeErr(w, http.StatusNotFound, errors.New("catalog source not found"))
		return
	}

	switch r.Method {
	case http.MethodPut:
		var body struct {
			Name    *string `json:"name"`
			URL     *string `json:"url"`
			Enabled *bool   `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		oldURL := sources[idx].URL
		urlChanged := false
		if body.URL != nil {
			if sources[idx].Builtin {
				writeErr(w, http.StatusBadRequest, errors.New("builtin catalog source url cannot be modified"))
				return
			}
			normURL, err := normalizeCatalogSourceURL(*body.URL)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			for j, other := range sources {
				if j != idx && other.URL == normURL {
					writeErr(w, http.StatusConflict, errors.New("catalog source url already exists"))
					return
				}
			}
			if normURL != oldURL {
				sources[idx].URL = normURL
				urlChanged = true
			}
		}
		if body.Name != nil {
			trimmed := strings.TrimSpace(*body.Name)
			if trimmed == "" {
				trimmed = defaultSourceNameForURL(sources[idx].URL, sources[idx].Builtin)
			}
			sources[idx].Name = trimmed
		}
		wasEnabled := sources[idx].Enabled
		if body.Enabled != nil {
			sources[idx].Enabled = *body.Enabled
		}
		if err := s.store.SavePluginCatalogSources(ctx, sources); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if urlChanged {
			s.deletePluginCatalogCacheEntry(oldURL)
		}
		if sources[idx].Enabled && (!wasEnabled || urlChanged) {
			fetchCtx, cancel := context.WithTimeout(ctx, pluginCatalogFetchTimeout)
			_, _, _ = s.fetchCatalogSourceConditional(fetchCtx, sources[idx])
			cancel()
		}
		statuses := s.buildSourceStatuses(sources)
		writeJSON(w, http.StatusOK, map[string]any{
			"source":  statuses[idx],
			"sources": statuses,
		})

	case http.MethodDelete:
		if sources[idx].Builtin {
			writeErr(w, http.StatusBadRequest, errors.New("builtin catalog source cannot be deleted"))
			return
		}
		removedURL := sources[idx].URL
		next := make([]store.PluginCatalogSource, 0, len(sources)-1)
		next = append(next, sources[:idx]...)
		next = append(next, sources[idx+1:]...)
		if err := s.store.SavePluginCatalogSources(ctx, next); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.deletePluginCatalogCacheEntry(removedURL)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"sources": s.buildSourceStatuses(next),
		})

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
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
	if isRunnerCatalogSourceURL(rawURL) {
		runnerID, remotePath, err := parseRunnerCatalogURL(rawURL)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		roots := s.runnerCatalogSourceRoots(r.Context(), runnerID)
		if len(roots) == 0 {
			writeErr(w, http.StatusForbidden, errors.New("runner plugin path must belong to an enabled runner catalog source"))
			return
		}
		if !s.isRunnerOnline(runnerID) {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("runner %s is offline", runnerID))
			return
		}
		// Pick the matching root (preferring exact prefix match; fall back to any configured root so Runner expands ~).
		orderedRoots := make([]string, 0, len(roots))
		for _, rt := range roots {
			cleanRt := strings.TrimRight(rt, "/")
			if remotePath == cleanRt || strings.HasPrefix(remotePath, cleanRt+"/") {
				orderedRoots = append([]string{rt}, orderedRoots...)
			} else {
				orderedRoots = append(orderedRoots, rt)
			}
		}

		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()

		var fetched *protocol.PluginBundleFetchResp
		var lastErr error
		for _, rt := range orderedRoots {
			reqEnv, eErr := protocol.NewEnvelope(protocol.TypePluginBundleFetch, protocol.PluginBundleFetchReq{
				Path:     remotePath,
				RootPath: rt,
			})
			if eErr != nil {
				lastErr = eErr
				continue
			}
			reqEnv.RunnerID = runnerID
			reply, rpcErr := s.callRunnerRPC(ctx, runnerID, reqEnv, 35*time.Second)
			if rpcErr != nil {
				lastErr = rpcErr
				break
			}
			var resp protocol.PluginBundleFetchResp
			if uErr := json.Unmarshal(reply.Payload, &resp); uErr != nil {
				lastErr = uErr
				break
			}
			if resp.Error != "" {
				lastErr = errors.New(resp.Error)
				continue
			}
			fetched = &resp
			break
		}
		if fetched == nil {
			status := http.StatusBadGateway
			if lastErr != nil && strings.Contains(strings.ToLower(lastErr.Error()), "outside configured") {
				status = http.StatusForbidden
			}
			if lastErr == nil {
				lastErr = errors.New("failed to fetch plugin bundle from runner")
			}
			writeErr(w, status, lastErr)
			return
		}
		archiveBytes, decErr := base64.StdEncoding.DecodeString(fetched.ArchiveB64)
		if decErr != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("invalid bundle payload from runner: %w", decErr))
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
		label := strings.TrimSpace(fetched.Filename)
		if label == "" {
			label = path.Base(remotePath)
		}
		rec, err := s.appPluginHost.InstallFromArchive(r.Context(), archiveBytes, label)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		s.reconcileProviderPlugin(r.Context(), rec.ID)
		s.syncPluginOrchestrators(r.Context())
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusCreated, rec)
		return
	}
	if isLocalCatalogSourceURL(rawURL) {
		localPath, err := localPathFromFileURL(rawURL)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		allowed := false
		for _, root := range s.localCatalogSourceRoots(r.Context()) {
			if isPathWithinDir(root, localPath) {
				allowed = true
				break
			}
		}
		if !allowed {
			writeErr(w, http.StatusForbidden, errors.New("local plugin path must be inside an enabled local catalog source"))
			return
		}
		info, statErr := os.Stat(localPath)
		if statErr != nil {
			writeErr(w, http.StatusBadRequest, statErr)
			return
		}
		var rec *store.AppPluginRecord
		if info.IsDir() {
			rec, err = s.appPluginHost.InstallFromDir(r.Context(), localPath)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
		} else {
			if info.Size() > 64<<20 {
				writeErr(w, http.StatusBadRequest, errors.New("plugin archive exceeds 64MB limit"))
				return
			}
			archiveBytes, rErr := os.ReadFile(localPath)
			if rErr != nil {
				writeErr(w, http.StatusBadRequest, rErr)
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
			rec, err = s.appPluginHost.InstallFromArchive(r.Context(), archiveBytes, filepath.Base(localPath))
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
		}
		s.reconcileProviderPlugin(r.Context(), rec.ID)
		s.syncPluginOrchestrators(r.Context())
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusCreated, rec)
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
	s.syncPluginOrchestrators(r.Context())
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
	s.syncPluginOrchestrators(r.Context())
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
	s.syncPluginOrchestrators(r.Context())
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
			s.syncPluginOrchestrators(ctx)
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
			s.syncPluginOrchestrators(ctx)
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

	if sub == "webhook" {
		s.handleAppPluginWebhook(w, r, pluginID)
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
				"ok":     false,
				"error":  err.Error(),
				"plugin": saved,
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

		ext := strings.ToLower(filepath.Ext(absAsset))
		themeParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("theme")))
		if (ext == ".html" || ext == ".htm") && (themeParam == "dark" || themeParam == "light") {
			rawHTML, rErr := os.ReadFile(absAsset)
			if rErr != nil {
				writeErr(w, http.StatusNotFound, rErr)
				return
			}
			q := r.URL.Query()
			overrides := make(map[string]string, len(pluginThemeTokenSpecs))
			for _, spec := range pluginThemeTokenSpecs {
				if v := q.Get(spec.QueryParam); v != "" {
					overrides[spec.Key] = v
				}
			}
			patched := injectPluginHTMLBootThemeWithOptions(rawHTML, pluginHTMLBootThemeOptions{
				PluginID: pluginID,
				Theme:    themeParam,
				Skin:     q.Get("skin"),
				Tokens:   overrides,
			})
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			http.ServeContent(w, r, filepath.Base(absAsset), time.Time{}, bytes.NewReader(patched))
			return
		}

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

var (
	reHTMLOpenTag  = regexp.MustCompile(`(?i)<html\b[^>]*>`)
	reBodyOpenTag  = regexp.MustCompile(`(?i)<body\b[^>]*>`)
	reHeadOpenTag  = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	reClassAttrDbl = regexp.MustCompile(`(?i)\bclass\s*=\s*"([^"]*)"`)
	reClassAttrSgl = regexp.MustCompile(`(?i)\bclass\s*=\s*'([^']*)'`)
)

func addTagThemeAttrs(openTag, theme string) string {
	dataAttr := fmt.Sprintf(` data-theme="%s"`, theme)
	hasDataTheme := strings.Contains(strings.ToLower(openTag), "data-theme=")
	if theme == "dark" {
		if reClassAttrDbl.MatchString(openTag) {
			openTag = reClassAttrDbl.ReplaceAllString(openTag, `class="$1 theme-dark dark"`)
		} else if reClassAttrSgl.MatchString(openTag) {
			openTag = reClassAttrSgl.ReplaceAllString(openTag, `class='$1 theme-dark dark'`)
		} else {
			openTag = openTag[:len(openTag)-1] + ` class="theme-dark dark">`
		}
	}
	if !hasDataTheme {
		openTag = openTag[:len(openTag)-1] + dataAttr + ">"
	}
	return openTag
}

// pluginThemeTokenSpec describes one of the fixed, safe theme fields shared with plugin
// iframes. Only these fields cross the host boundary: arbitrary CSS property names or style
// text are never accepted. Keep keys and query params in sync with
// clients/web/src/features/PluginHostFrame.tsx.
type pluginThemeTokenSpec struct {
	Key        string
	CSSVar     string
	QueryParam string
}

var pluginThemeTokenSpecs = []pluginThemeTokenSpec{
	{Key: "background", CSSVar: "--color-background", QueryParam: "t_background"},
	{Key: "foreground", CSSVar: "--color-foreground", QueryParam: "t_foreground"},
	{Key: "card", CSSVar: "--color-card", QueryParam: "t_card"},
	{Key: "sidebar", CSSVar: "--color-sidebar", QueryParam: "t_sidebar"},
	{Key: "border", CSSVar: "--color-border", QueryParam: "t_border"},
	{Key: "accent", CSSVar: "--color-accent", QueryParam: "t_accent"},
	{Key: "accentSoft", CSSVar: "--color-accent-soft", QueryParam: "t_accent_soft"},
}

const pluginThemeDefaultSkin = "default"

var (
	rePluginThemeColor = regexp.MustCompile(`^(?:#[0-9a-fA-F]{3,8}|(?:rgb|rgba|hsl|hsla|oklch|oklab|lab|lch|color)\(\s*[0-9a-zA-Z%.,/+\-\s]+\)|[a-zA-Z]{3,20})$`)
	rePluginThemeSkin  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

func defaultPluginThemeTokens(theme string) map[string]string {
	if theme == "dark" {
		return map[string]string{
			"background": "#18191d",
			"foreground": "#f4f5f7",
			"card":       "#212329",
			"sidebar":    "#131418",
			"border":     "rgba(255, 255, 255, 0.095)",
			"accent":     "#4f94ff",
			"accentSoft": "rgba(79, 148, 255, 0.16)",
		}
	}
	return map[string]string{
		"background": "#ffffff",
		"foreground": "#18181b",
		"card":       "#ffffff",
		"sidebar":    "#f4f5f7",
		"border":     "rgba(15, 23, 42, 0.10)",
		"accent":     "#2563eb",
		"accentSoft": "rgba(37, 99, 235, 0.09)",
	}
}

func sanitizePluginThemeColor(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || len(v) > 80 || strings.ContainsAny(v, `;{}<>"'\\`) {
		return ""
	}
	if !rePluginThemeColor.MatchString(v) {
		return ""
	}
	return v
}

func sanitizePluginThemeSkin(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !rePluginThemeSkin.MatchString(s) {
		return pluginThemeDefaultSkin
	}
	return s
}

func resolvePluginThemeTokens(theme string, overrides map[string]string) map[string]string {
	resolved := defaultPluginThemeTokens(theme)
	for _, spec := range pluginThemeTokenSpecs {
		if raw, ok := overrides[spec.Key]; ok {
			if v := sanitizePluginThemeColor(raw); v != "" {
				resolved[spec.Key] = v
			}
		}
	}
	return resolved
}

// Older first-party UIs define private palettes on :root and body.theme-dark.
// Bridge only those known aliases; never claim generic names in other plugins.
func legacyPluginThemeCSS(pluginID string) string {
	var panels string
	switch pluginID {
	case "nex-plugin-notes":
		panels = `--sidebar-bg:var(--color-sidebar);--popover-bg:var(--color-card);--bg-subtle:var(--color-card);--surface-solid:var(--color-sidebar);--code-bg:var(--color-sidebar);--cm-selection:var(--color-accent-soft);`
	case "nex-plugin-kanban":
		panels = `--surface:var(--color-sidebar);--card-bg:var(--color-card);--surface-2:color-mix(in srgb,var(--color-sidebar),var(--color-foreground) 6%);`
	case "nex-plugin-im-host":
		panels = `--panel:var(--color-card);--panel-alt:var(--color-sidebar);`
	default:
		return ""
	}
	return `<style id="nex-host-legacy-theme">html:root[data-theme][data-nex-theme],html[data-nex-theme] body[data-theme]{
		--bg:var(--color-background);--text:var(--color-foreground);--border:var(--color-border);
		--accent:var(--color-accent);--accent-soft:var(--color-accent-soft);
		--muted:color-mix(in srgb,var(--color-foreground) 75%,var(--color-background));
		--text-secondary:var(--muted);` + panels + `}</style>`
}

type pluginHTMLBootThemeOptions struct {
	PluginID string
	Theme    string
	Skin     string
	Tokens   map[string]string
}

// injectPluginHTMLBootTheme stamps initial dark/light classes and zero-specificity background
// styling into plugin HTML documents so sandboxed iframes paint in the host's theme on frame 0
// without flashing white in dark mode.
func injectPluginHTMLBootTheme(raw []byte, theme string) []byte {
	return injectPluginHTMLBootThemeWithOptions(raw, pluginHTMLBootThemeOptions{Theme: theme})
}

// injectPluginHTMLBootThemeWithOptions additionally injects the fixed host theme tokens and
// the lightweight window.NexPlugin theme SDK so plugins can read and follow live theme changes.
func injectPluginHTMLBootThemeWithOptions(raw []byte, opts pluginHTMLBootThemeOptions) []byte {
	html := string(raw)
	theme := "light"
	if strings.EqualFold(strings.TrimSpace(opts.Theme), "dark") {
		theme = "dark"
	}
	skin := sanitizePluginThemeSkin(opts.Skin)
	tokens := resolvePluginThemeTokens(theme, opts.Tokens)

	var tokenCSS strings.Builder
	for _, spec := range pluginThemeTokenSpecs {
		fmt.Fprintf(&tokenCSS, "%s:%s;", spec.CSSVar, tokens[spec.Key])
	}
	bg := tokens["background"]
	bootSnippet := fmt.Sprintf(
		`<meta name="color-scheme" content="%s">`+
			`<style id="nex-host-boot-theme">:where(html){color-scheme:%s;background-color:var(--color-background,%s);%s}:where(body){background-color:var(--color-background,%s);color:var(--color-foreground,%s);}:where(html.theme-dark,html.dark){color-scheme:dark;background-color:#17181c;background-color:var(--color-background,%s);}:where(body.theme-dark,body.dark){background-color:var(--color-background,%s);}</style>`,
		theme, theme, bg, tokenCSS.String(), bg, tokens["foreground"], bg, bg,
	)
	initialState, _ := json.Marshal(map[string]any{
		"theme":  theme,
		"skin":   skin,
		"tokens": tokens,
	})
	bootSnippet += legacyPluginThemeCSS(opts.PluginID)
	bootSnippet += pluginThemeBootScriptPrefix + string(initialState) + pluginThemeBootScriptSuffix

	if loc := reHTMLOpenTag.FindStringIndex(html); loc != nil {
		html = html[:loc[0]] + addTagThemeAttrs(html[loc[0]:loc[1]], theme) + html[loc[1]:]
	}
	if loc := reHeadOpenTag.FindStringIndex(html); loc != nil {
		html = html[:loc[1]] + bootSnippet + html[loc[1]:]
	} else {
		html = bootSnippet + html
	}
	if loc := reBodyOpenTag.FindStringIndex(html); loc != nil {
		html = html[:loc[0]] + addTagThemeAttrs(html[loc[0]:loc[1]], theme) + html[loc[1]:]
	}
	return []byte(html)
}

// pluginThemeBootScriptPrefix/Suffix wrap the serialized initial theme state to build the
// inline SDK: it applies host theme updates (nex.host.init / nex.theme.change), keeps the
// legacy dark/theme-dark/data-theme hooks in sync, and exposes window.NexPlugin.theme plus
// window.nex.ui.{getTheme,onThemeChange}.
const pluginThemeBootScriptPrefix = `<script id="nex-host-theme-sdk">(function(){` +
	`var FIELDS=[["background","--color-background"],["foreground","--color-foreground"],["card","--color-card"],["sidebar","--color-sidebar"],["border","--color-border"],["accent","--color-accent"],["accentSoft","--color-accent-soft"]];` +
	`var COLOR=/^(?:#[0-9a-fA-F]{3,8}|(?:rgb|rgba|hsl|hsla|oklch|oklab|lab|lch|color)\(\s*[0-9a-zA-Z%.,/+\-\s]+\)|[a-zA-Z]{3,20})$/;` +
	`var SKIN=/^[A-Za-z0-9._-]{1,64}$/;` +
	`var state=`

const pluginThemeBootScriptSuffix = `;` +
	`var listeners=[];` +
	`function copyTokens(t){var o={};for(var i=0;i<FIELDS.length;i++){var k=FIELDS[i][0];o[k]=(t&&typeof t[k]==='string')?t[k]:'';}return o;}` +
	`function snapshot(){return {theme:state.theme,skin:state.skin,tokens:copyTokens(state.tokens)};}` +
	`function same(a,b){if(a.theme!==b.theme||a.skin!==b.skin)return false;for(var i=0;i<FIELDS.length;i++){var k=FIELDS[i][0];if(a.tokens[k]!==b.tokens[k])return false;}return true;}` +
	`function safeColor(v){v=String(v==null?'':v).trim();if(!v||v.length>80||/[;{}<>"'\\]/.test(v))return '';return COLOR.test(v)?v:'';}` +
	`function safeSkin(v){v=String(v==null?'':v).trim();return SKIN.test(v)?v:'default';}` +
	`function apply(theme,skin,tokens){` +
	`var r=document.documentElement;if(!r)return;` +
	`if(theme==='dark'||theme==='light'){var d=theme==='dark';state.theme=theme;r.classList.toggle('theme-dark',d);r.classList.toggle('dark',d);r.dataset.theme=theme;r.style.colorScheme=theme;if(document.body){document.body.classList.toggle('theme-dark',d);document.body.classList.toggle('dark',d);document.body.dataset.theme=theme;}}` +
	`if(typeof skin==='string'){var s=safeSkin(skin);state.skin=s;r.dataset.nexTheme=s;if(document.body)document.body.dataset.nexTheme=s;}` +
	`if(tokens&&typeof tokens==='object'){for(var i=0;i<FIELDS.length;i++){var k=FIELDS[i][0],v=safeColor(tokens[k]);if(v){state.tokens[k]=v;r.style.setProperty(FIELDS[i][1],v);}}}` +
	`}` +
	`function commit(theme,skin,tokens){var before=snapshot();apply(theme,skin,tokens);var after=snapshot();if(same(before,after))return;try{window.dispatchEvent(new CustomEvent('nex-theme-change',{detail:after}));}catch(e){}var current=listeners.slice();for(var i=0;i<current.length;i++){try{current[i](snapshot());}catch(e){}}}` +
	`function onMessage(e){var d=e.data;if(e.source!==window.parent||!d||typeof d!=='object')return;if(d.type==='nex.host.init'||d.type==='nex.theme.change'||d.type==='nex.theme')commit(d.theme,d.skin,d.tokens);}` +
	`window.addEventListener('message',onMessage);` +
	`function syncDocument(){apply(state.theme,state.skin,state.tokens);}` +
	`syncDocument();if(!document.body)document.addEventListener('DOMContentLoaded',syncDocument,{once:true});` +
	`var themeApi={get:snapshot,tokens:function(){return copyTokens(state.tokens);},onChange:function(cb){if(typeof cb!=='function')return function(){};listeners.push(cb);return function(){var i=listeners.indexOf(cb);if(i>=0)listeners.splice(i,1);};}};` +
	`var sdk=(window.NexPlugin&&typeof window.NexPlugin==='object')?window.NexPlugin:{};` +
	`sdk.version=1;sdk.theme=themeApi;sdk.getTheme=themeApi.get;sdk.getThemeTokens=themeApi.tokens;sdk.onThemeChange=themeApi.onChange;window.NexPlugin=sdk;` +
	`try{var nex=(window.nex&&typeof window.nex==='object')?window.nex:{};var ui=(nex.ui&&typeof nex.ui==='object')?nex.ui:{};ui.getTheme=themeApi.get;ui.onThemeChange=themeApi.onChange;nex.ui=ui;nex.theme=themeApi;window.nex=nex;}catch(e){}` +
	`})();</script>`
