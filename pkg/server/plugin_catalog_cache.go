package server

import (
	"archive/zip"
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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

const (
	pluginCatalogCacheFileName = "plugin_catalog_cache.json"
	pluginCatalogCacheTTL      = 15 * time.Minute
	pluginCatalogFailCooldown  = 2 * time.Minute
	pluginCatalogFetchTimeout  = 10 * time.Second
)

type pluginCatalogSourceStatus struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	URL           string `json:"url"`
	Enabled       bool   `json:"enabled"`
	Builtin       bool   `json:"builtin,omitempty"`
	Cached        bool   `json:"cached"`
	ItemCount     int    `json:"item_count"`
	LastCheckedAt int64  `json:"last_checked_at"`
	LastChangedAt int64  `json:"last_changed_at"`
	Error         string `json:"error,omitempty"`
}

type cachedPluginCatalogSource struct {
	URL           string              `json:"url"`
	ETag          string              `json:"etag,omitempty"`
	LastModified  string              `json:"last_modified,omitempty"`
	ContentSHA256 string              `json:"content_sha256,omitempty"`
	Official      []pluginCatalogItem `json:"official"`
	Community     []pluginCatalogItem `json:"community"`
	UpdatedAt     int64               `json:"updated_at"`
	LastCheckedAt int64               `json:"last_checked_at"`
	LastChangedAt int64               `json:"last_changed_at"`
	LastFailAt    int64               `json:"last_fail_at,omitempty"`
	LastError     string              `json:"last_error,omitempty"`
	HasData       bool                `json:"has_data"`
}

type pluginCatalogDiskSnapshot struct {
	Version int                                   `json:"version"`
	Entries map[string]*cachedPluginCatalogSource `json:"entries"`
}

type pluginCatalogCache struct {
	mu         sync.RWMutex
	diskLoaded bool
	entries    map[string]*cachedPluginCatalogSource
	refreshMu  sync.Mutex
	inFlight   map[string]chan struct{}
}

func (s *Server) pluginCatalogCachePath() string {
	if s.store == nil || s.store.DataDir() == "" {
		return ""
	}
	return filepath.Join(s.store.DataDir(), pluginCatalogCacheFileName)
}

func (s *Server) ensureDiskPluginCatalogLoaded() {
	s.pluginCatalogCache.mu.RLock()
	loaded := s.pluginCatalogCache.diskLoaded
	s.pluginCatalogCache.mu.RUnlock()
	if loaded {
		return
	}

	s.pluginCatalogCache.mu.Lock()
	defer s.pluginCatalogCache.mu.Unlock()
	if s.pluginCatalogCache.diskLoaded {
		return
	}
	s.pluginCatalogCache.diskLoaded = true
	if s.pluginCatalogCache.entries == nil {
		s.pluginCatalogCache.entries = make(map[string]*cachedPluginCatalogSource)
	}

	p := s.pluginCatalogCachePath()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 {
		return
	}
	var snap pluginCatalogDiskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil || snap.Entries == nil {
		return
	}
	for k, v := range snap.Entries {
		if v == nil || strings.TrimSpace(k) == "" {
			continue
		}
		if v.Official == nil {
			v.Official = []pluginCatalogItem{}
		}
		if v.Community == nil {
			v.Community = []pluginCatalogItem{}
		}
		s.pluginCatalogCache.entries[k] = v
	}
}

func (s *Server) savePluginCatalogCacheToDiskLocked() {
	p := s.pluginCatalogCachePath()
	if p == "" {
		return
	}
	snap := pluginCatalogDiskSnapshot{
		Version: 1,
		Entries: s.pluginCatalogCache.entries,
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, p)
	}
}

func (s *Server) deletePluginCatalogCacheEntry(sourceURL string) {
	s.ensureDiskPluginCatalogLoaded()
	s.pluginCatalogCache.mu.Lock()
	delete(s.pluginCatalogCache.entries, sourceURL)
	s.savePluginCatalogCacheToDiskLocked()
	s.pluginCatalogCache.mu.Unlock()
}

func (s *Server) getPluginCatalogCacheEntry(sourceURL string) *cachedPluginCatalogSource {
	s.ensureDiskPluginCatalogLoaded()
	s.pluginCatalogCache.mu.RLock()
	defer s.pluginCatalogCache.mu.RUnlock()
	ent := s.pluginCatalogCache.entries[sourceURL]
	if ent == nil {
		return nil
	}
	cp := *ent
	cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
	cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
	return &cp
}

func isLocalCatalogSourceURL(rawURL string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "file://")
}

func isRunnerCatalogSourceURL(rawURL string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "runner://")
}

func isDirectCatalogSourceURL(rawURL string) bool {
	return isLocalCatalogSourceURL(rawURL) || isRunnerCatalogSourceURL(rawURL)
}

func runnerCatalogURL(runnerID, remotePath string) string {
	slashed := strings.ReplaceAll(strings.TrimSpace(remotePath), "\\", "/")
	if strings.HasPrefix(slashed, "/") {
		return "runner://" + runnerID + slashed
	}
	return "runner://" + runnerID + "/" + slashed
}

func parseRunnerCatalogURL(rawURL string) (runnerID, remotePath string, err error) {
	trimmed := strings.TrimSpace(rawURL)
	if !isRunnerCatalogSourceURL(trimmed) {
		return "", "", errors.New("not a runner:// url")
	}
	rest := trimmed[len("runner://"):]
	slashIdx := strings.IndexByte(rest, '/')
	if slashIdx <= 0 {
		return "", "", errors.New("invalid runner:// source (expected runner://<runner-id>/<path>)")
	}
	runnerID = strings.TrimSpace(rest[:slashIdx])
	rawPath := rest[slashIdx:] // starts with '/'
	if runnerID == "" || rawPath == "/" {
		return "", "", errors.New("invalid runner:// source (runner id and path are required)")
	}
	rawPath = strings.ReplaceAll(rawPath, "\\", "/")
	// Strip leading '/' before ~/ or Windows drive letter C:/
	if strings.HasPrefix(rawPath, "/~/") || rawPath == "/~" {
		rawPath = rawPath[1:]
	} else if len(rawPath) >= 3 && rawPath[0] == '/' && rawPath[2] == ':' {
		rawPath = rawPath[1:]
	}
	remotePath = path.Clean(rawPath)
	if remotePath == "." || remotePath == "" {
		return "", "", errors.New("invalid path in runner:// source")
	}
	return runnerID, remotePath, nil
}

func fileURLForLocalPath(localPath string) string {
	slashed := filepath.ToSlash(filepath.Clean(localPath))
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func localPathFromFileURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || strings.ToLower(u.Scheme) != "file" {
		return "", errors.New("not a file:// url")
	}
	p := u.Path
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		p = "//" + u.Host + p
	}
	if p == "" {
		return "", errors.New("empty file:// path")
	}
	// On Windows file:///C:/... has a leading slash before drive letter.
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	cleaned := filepath.Clean(filepath.FromSlash(p))
	if !filepath.IsAbs(cleaned) {
		return "", errors.New("local catalog path must be absolute")
	}
	return cleaned, nil
}

func expandCatalogLocalPath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func normalizeCatalogSourceURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return "", errors.New("source url or local path is required")
	}
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host == "" {
			return "", errors.New("invalid catalog source url")
		}
		return u, nil
	}
	if strings.HasPrefix(lower, "file://") {
		lp, err := localPathFromFileURL(u)
		if err != nil {
			return "", err
		}
		return fileURLForLocalPath(lp), nil
	}
	if strings.HasPrefix(lower, "runner://") {
		rid, rPath, err := parseRunnerCatalogURL(u)
		if err != nil {
			return "", err
		}
		return runnerCatalogURL(rid, rPath), nil
	}
	// Accept bare local absolute paths or ~/... paths.
	expanded := expandCatalogLocalPath(u)
	if filepath.IsAbs(expanded) {
		return fileURLForLocalPath(expanded), nil
	}
	return "", errors.New("invalid catalog source (use http(s):// URL, runner://<id>/<path>, or absolute local path)")
}

func defaultSourceNameForURL(rawURL string, builtin bool) string {
	if builtin && rawURL == defaultPluginCatalogURL {
		return "Nex Official"
	}
	if isLocalCatalogSourceURL(rawURL) {
		if lp, err := localPathFromFileURL(rawURL); err == nil {
			base := filepath.Base(lp)
			dir := lp
			if strings.HasSuffix(strings.ToLower(base), ".json") {
				dir = filepath.Dir(lp)
				base = filepath.Base(dir)
			}
			if strings.EqualFold(base, "dist") || strings.EqualFold(base, "plugins") {
				parent := filepath.Base(filepath.Dir(dir))
				if parent != "" && parent != "." && parent != string(filepath.Separator) {
					return parent + "/" + base
				}
			}
			if base != "" && base != "." && base != string(filepath.Separator) {
				return base
			}
			return lp
		}
	}
	if isRunnerCatalogSourceURL(rawURL) {
		if rid, rp, err := parseRunnerCatalogURL(rawURL); err == nil {
			label := path.Base(rp)
			dir := rp
			if strings.HasSuffix(strings.ToLower(label), ".json") {
				dir = path.Dir(rp)
				label = path.Base(dir)
			}
			if strings.EqualFold(label, "dist") || strings.EqualFold(label, "plugins") {
				parent := path.Base(path.Dir(dir))
				if parent != "" && parent != "." && parent != "/" {
					label = parent + "/" + label
				}
			}
			if label != "" && label != "." && label != "/" {
				return rid + ": " + label
			}
			return rid
		}
	}
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}

func isPathWithinDir(rootDir, targetPath string) bool {
	rel, err := filepath.Rel(filepath.Clean(rootDir), filepath.Clean(targetPath))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *Server) localCatalogSourceRoots(ctx context.Context) []string {
	sources := s.resolvePluginCatalogSources(ctx)
	roots := make([]string, 0)
	for _, src := range sources {
		if !src.Enabled || !isLocalCatalogSourceURL(src.URL) {
			continue
		}
		lp, err := localPathFromFileURL(src.URL)
		if err != nil {
			continue
		}
		info, statErr := os.Stat(lp)
		if statErr == nil && !info.IsDir() {
			roots = append(roots, filepath.Dir(lp))
		} else {
			roots = append(roots, lp)
		}
	}
	return roots
}

func resolveCatalogItemDownloadURL(item *pluginCatalogItem, sourceURL string, localBaseDir string) {
	dl := strings.TrimSpace(item.DownloadURL)
	fn := strings.TrimSpace(item.Filename)
	if localBaseDir != "" {
		if dl == "" && fn != "" {
			dl = fn
		}
		if dl == "" {
			return
		}
		lower := strings.ToLower(dl)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return
		}
		if strings.HasPrefix(lower, "file://") {
			if lp, err := localPathFromFileURL(dl); err == nil && isPathWithinDir(localBaseDir, lp) {
				item.DownloadURL = fileURLForLocalPath(lp)
			}
			return
		}
		candidate := dl
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(localBaseDir, candidate)
		}
		candidate = filepath.Clean(candidate)
		if isPathWithinDir(localBaseDir, candidate) {
			item.DownloadURL = fileURLForLocalPath(candidate)
		}
		return
	}
	// Remote HTTP source: resolve missing download_url from filename relative to catalog URL.
	lowerSrc := strings.ToLower(strings.TrimSpace(sourceURL))
	if dl == "" && fn != "" && (strings.HasPrefix(lowerSrc, "http://") || strings.HasPrefix(lowerSrc, "https://")) {
		if base, err := url.Parse(sourceURL); err == nil {
			relPath := fn
			if !strings.HasPrefix(relPath, "/") && !strings.HasSuffix(base.Path, "/") {
				dir := strings.TrimRight(path.Dir(base.Path), "/")
				base.Path = dir + "/"
			}
			if resolved, rErr := base.Parse(relPath); rErr == nil {
				item.DownloadURL = resolved.String()
			}
		}
	}
}

func decodeCatalogPayload(raw []byte, src store.PluginCatalogSource, localBaseDir string, nowMs int64) (officialItems, communityItems []pluginCatalogItem, updatedAt int64, err error) {
	var decoded struct {
		Official    []pluginCatalogItem `json:"official"`
		Community   []pluginCatalogItem `json:"community"`
		Plugins     []pluginCatalogItem `json:"plugins"`
		UpdatedAt   int64               `json:"updated_at"`
		GeneratedAt int64               `json:"generated_at"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, nil, 0, err
	}

	officialItems = make([]pluginCatalogItem, 0, len(decoded.Official))
	communityItems = make([]pluginCatalogItem, 0, len(decoded.Community))
	for _, it := range decoded.Official {
		resolveCatalogItemDownloadURL(&it, src.URL, localBaseDir)
		officialItems = append(officialItems, it)
	}
	for _, it := range decoded.Community {
		resolveCatalogItemDownloadURL(&it, src.URL, localBaseDir)
		communityItems = append(communityItems, it)
	}
	if len(decoded.Plugins) > 0 {
		if src.Builtin {
			if len(officialItems) == 0 {
				for _, it := range decoded.Plugins {
					resolveCatalogItemDownloadURL(&it, src.URL, localBaseDir)
					officialItems = append(officialItems, it)
				}
			}
		} else {
			for _, it := range decoded.Plugins {
				resolveCatalogItemDownloadURL(&it, src.URL, localBaseDir)
				if it.Official {
					officialItems = append(officialItems, it)
				} else {
					communityItems = append(communityItems, it)
				}
			}
		}
	}

	updatedAt = decoded.UpdatedAt
	if updatedAt == 0 {
		updatedAt = decoded.GeneratedAt
	}
	if updatedAt == 0 {
		updatedAt = nowMs / 1000
	}
	return officialItems, communityItems, updatedAt, nil
}

func manifestToCatalogItem(m *appplugin.Manifest, downloadURL, filename, sha256Hex string) pluginCatalogItem {
	it := pluginCatalogItem{
		ID:          m.ID,
		Name:        m.Name,
		Version:     m.Version,
		Description: m.Description,
		Icon:        m.Icon,
		Runtime:     m.Runtime,
		Targets:     m.Targets,
		Provides:    m.Provides,
		Permissions: m.Permissions,
		Filename:    filename,
		DownloadURL: downloadURL,
		SHA256:      sha256Hex,
		Official:    false,
		Author:      "Local",
	}
	if m.Provider != nil {
		it.Provider = m.Provider
	}
	if len(m.Workflows) > 0 {
		wfs := make([]any, 0, len(m.Workflows))
		for _, w := range m.Workflows {
			wfs = append(wfs, w)
		}
		it.Workflows = wfs
	}
	if len(m.Skills) > 0 {
		sks := make([]any, 0, len(m.Skills))
		for _, sk := range m.Skills {
			sks = append(sks, sk)
		}
		it.Skills = sks
	}
	if m.UI != nil {
		it.UI = m.UI
	}
	return it
}

func readManifestFromArchiveFile(archivePath string) (*appplugin.Manifest, string, error) {
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	shaHex := hex.EncodeToString(sum[:])

	zr, err := zip.NewReader(strings.NewReader(string(raw)), int64(len(raw)))
	if err != nil {
		return nil, "", err
	}
	var manifestFile *zip.File
	for _, f := range zr.File {
		clean := path.Clean(strings.TrimPrefix(f.Name, "./"))
		if clean == "manifest.json" {
			manifestFile = f
			break
		}
		parts := strings.Split(clean, "/")
		if len(parts) == 2 && parts[1] == "manifest.json" && manifestFile == nil {
			manifestFile = f
		}
	}
	if manifestFile == nil {
		return nil, "", errors.New("archive missing manifest.json")
	}
	rc, err := manifestFile.Open()
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	mBytes, err := io.ReadAll(io.LimitReader(rc, 2<<20))
	if err != nil {
		return nil, "", err
	}
	m, err := appplugin.ParseManifest(mBytes)
	if err != nil {
		return nil, "", err
	}
	return m, shaHex, nil
}

func scanLocalPluginDir(dir string) ([]pluginCatalogItem, string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	items := make([]pluginCatalogItem, 0)
	h := sha256.New()
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		if !ent.IsDir() && strings.HasSuffix(strings.ToLower(name), ".nexapp") {
			m, shaHex, mErr := readManifestFromArchiveFile(full)
			if mErr != nil {
				continue
			}
			items = append(items, manifestToCatalogItem(m, fileURLForLocalPath(full), name, shaHex))
			_, _ = io.WriteString(h, "archive:"+name+":"+shaHex+"\n")
			continue
		}
		if ent.IsDir() {
			mPath := filepath.Join(full, "manifest.json")
			mBytes, rErr := os.ReadFile(mPath)
			if rErr != nil {
				continue
			}
			m, pErr := appplugin.ParseManifest(mBytes)
			if pErr != nil {
				continue
			}
			items = append(items, manifestToCatalogItem(m, fileURLForLocalPath(full), "", ""))
			mSum := sha256.Sum256(mBytes)
			_, _ = io.WriteString(h, "dir:"+name+":"+hex.EncodeToString(mSum[:])+"\n")
		}
	}
	return items, hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Server) fetchLocalCatalogSource(src store.PluginCatalogSource, existing *cachedPluginCatalogSource, nowMs int64, recordError func(error) (*cachedPluginCatalogSource, bool, error)) (*cachedPluginCatalogSource, bool, error) {
	localPath, err := localPathFromFileURL(src.URL)
	if err != nil {
		return recordError(err)
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return recordError(err)
	}

	var indexFilePath string
	if !info.IsDir() {
		indexFilePath = localPath
	} else {
		candidates := []string{
			filepath.Join(localPath, "catalog.json"),
			filepath.Join(localPath, "index.json"),
			filepath.Join(localPath, "plugins.json"),
			filepath.Join(localPath, "dist", "catalog.json"),
			filepath.Join(localPath, "dist", "index.json"),
		}
		for _, c := range candidates {
			if st, sErr := os.Stat(c); sErr == nil && !st.IsDir() {
				indexFilePath = c
				break
			}
		}
	}

	var officialItems, communityItems []pluginCatalogItem
	var contentHash string
	var updatedAt int64

	if indexFilePath != "" {
		raw, rErr := os.ReadFile(indexFilePath)
		if rErr != nil {
			return recordError(rErr)
		}
		sum := sha256.Sum256(raw)
		contentHash = hex.EncodeToString(sum[:])

		if existing != nil && existing.HasData && existing.ContentSHA256 == contentHash {
			s.pluginCatalogCache.mu.Lock()
			ent := s.pluginCatalogCache.entries[src.URL]
			if ent != nil {
				ent.LastCheckedAt = nowMs
				ent.LastFailAt = 0
				ent.LastError = ""
				s.savePluginCatalogCacheToDiskLocked()
				cp := *ent
				cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
				cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
				s.pluginCatalogCache.mu.Unlock()
				return &cp, false, nil
			}
			s.pluginCatalogCache.mu.Unlock()
		}

		var decErr error
		officialItems, communityItems, updatedAt, decErr = decodeCatalogPayload(raw, src, filepath.Dir(indexFilePath), nowMs)
		if decErr != nil {
			return recordError(decErr)
		}
	} else {
		// Auto-scan directory (or <dir>/plugins if repo root has a plugins/ folder).
		scanDir := localPath
		scanned, hash, scanErr := scanLocalPluginDir(scanDir)
		if scanErr != nil {
			return recordError(scanErr)
		}
		if len(scanned) == 0 {
			pluginsSub := filepath.Join(localPath, "plugins")
			if st, sErr := os.Stat(pluginsSub); sErr == nil && st.IsDir() {
				if subItems, subHash, subErr := scanLocalPluginDir(pluginsSub); subErr == nil && len(subItems) > 0 {
					scanned = subItems
					hash = subHash
				}
			}
		}
		contentHash = hash
		if existing != nil && existing.HasData && existing.ContentSHA256 == contentHash {
			s.pluginCatalogCache.mu.Lock()
			ent := s.pluginCatalogCache.entries[src.URL]
			if ent != nil {
				ent.LastCheckedAt = nowMs
				ent.LastFailAt = 0
				ent.LastError = ""
				s.savePluginCatalogCacheToDiskLocked()
				cp := *ent
				cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
				cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
				s.pluginCatalogCache.mu.Unlock()
				return &cp, false, nil
			}
			s.pluginCatalogCache.mu.Unlock()
		}
		officialItems = []pluginCatalogItem{}
		communityItems = scanned
		updatedAt = nowMs / 1000
	}

	s.pluginCatalogCache.mu.Lock()
	if s.pluginCatalogCache.entries == nil {
		s.pluginCatalogCache.entries = make(map[string]*cachedPluginCatalogSource)
	}
	ent := &cachedPluginCatalogSource{
		URL:           src.URL,
		ContentSHA256: contentHash,
		Official:      officialItems,
		Community:     communityItems,
		UpdatedAt:     updatedAt,
		LastCheckedAt: nowMs,
		LastChangedAt: nowMs,
		LastFailAt:    0,
		LastError:     "",
		HasData:       true,
	}
	s.pluginCatalogCache.entries[src.URL] = ent
	s.savePluginCatalogCacheToDiskLocked()
	cp := *ent
	cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
	cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
	s.pluginCatalogCache.mu.Unlock()
	return &cp, true, nil
}

func (s *Server) defaultPluginCatalogSources() []store.PluginCatalogSource {
	rawList := strings.TrimSpace(s.cfg.PluginCatalogURL)
	if rawList == "" {
		rawList = defaultPluginCatalogURL
	}
	parts := strings.Split(rawList, ",")
	out := make([]store.PluginCatalogSource, 0, len(parts))
	seen := make(map[string]bool)
	for _, part := range parts {
		u, err := normalizeCatalogSourceURL(part)
		if err != nil || seen[u] {
			continue
		}
		seen[u] = true
		isFirst := len(out) == 0
		id := "official"
		if !isFirst {
			id = fmt.Sprintf("default-%d", len(out)+1)
		}
		out = append(out, store.PluginCatalogSource{
			ID:      id,
			Name:    defaultSourceNameForURL(u, isFirst),
			URL:     u,
			Enabled: true,
			Builtin: isFirst,
		})
	}
	if len(out) == 0 {
		out = append(out, store.PluginCatalogSource{
			ID:      "official",
			Name:    "Nex Official",
			URL:     defaultPluginCatalogURL,
			Enabled: true,
			Builtin: true,
		})
	}
	return out
}

func (s *Server) resolvePluginCatalogSources(ctx context.Context) []store.PluginCatalogSource {
	if s.store != nil {
		saved, exists, err := s.store.GetPluginCatalogSources(ctx)
		if err == nil && exists && len(saved) > 0 {
			out := make([]store.PluginCatalogSource, 0, len(saved))
			seen := make(map[string]bool, len(saved))
			for i, src := range saved {
				u, uErr := normalizeCatalogSourceURL(src.URL)
				if uErr != nil || seen[u] {
					continue
				}
				seen[u] = true
				src.URL = u
				if strings.TrimSpace(src.ID) == "" {
					src.ID = fmt.Sprintf("src-%d", i+1)
				}
				if strings.TrimSpace(src.Name) == "" {
					src.Name = defaultSourceNameForURL(u, src.Builtin)
				}
				out = append(out, src)
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	return s.defaultPluginCatalogSources()
}

func (s *Server) runnerCatalogSourceRoots(ctx context.Context, runnerID string) []string {
	sources := s.resolvePluginCatalogSources(ctx)
	roots := make([]string, 0)
	for _, src := range sources {
		if !src.Enabled || !isRunnerCatalogSourceURL(src.URL) {
			continue
		}
		rid, rp, err := parseRunnerCatalogURL(src.URL)
		if err != nil || rid != runnerID {
			continue
		}
		roots = append(roots, rp)
	}
	return roots
}

func resolveRunnerItemDownloadURL(item *pluginCatalogItem, runnerID, runnerBaseDir string) {
	dl := strings.TrimSpace(item.DownloadURL)
	fn := strings.TrimSpace(item.Filename)
	if dl == "" && fn != "" {
		dl = fn
	}
	if dl == "" {
		return
	}
	lower := strings.ToLower(dl)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "runner://") {
		return
	}
	baseSlash := strings.ReplaceAll(strings.TrimSpace(runnerBaseDir), "\\", "/")
	dlSlash := strings.ReplaceAll(dl, "\\", "/")
	var target string
	if strings.HasPrefix(dlSlash, "/") || (len(dlSlash) >= 2 && dlSlash[1] == ':') {
		target = path.Clean(dlSlash)
	} else {
		target = path.Clean(strings.TrimRight(baseSlash, "/") + "/" + dlSlash)
	}
	// Ensure resolved path stays within baseSlash.
	baseClean := path.Clean(baseSlash)
	if baseClean != "" && target != baseClean && !strings.HasPrefix(target, strings.TrimRight(baseClean, "/")+"/") {
		return
	}
	item.DownloadURL = runnerCatalogURL(runnerID, target)
}

func (s *Server) fetchRunnerCatalogSource(ctx context.Context, src store.PluginCatalogSource, existing *cachedPluginCatalogSource, nowMs int64, recordError func(error) (*cachedPluginCatalogSource, bool, error)) (*cachedPluginCatalogSource, bool, error) {
	runnerID, remotePath, err := parseRunnerCatalogURL(src.URL)
	if err != nil {
		return recordError(err)
	}
	if !s.isRunnerOnline(runnerID) {
		return recordError(fmt.Errorf("runner %s is offline", runnerID))
	}

	knownSHA := ""
	if existing != nil && existing.HasData {
		knownSHA = existing.ContentSHA256
	}
	reqEnv, err := protocol.NewEnvelope(protocol.TypePluginCatalogFetch, protocol.PluginCatalogFetchReq{
		Path:        remotePath,
		KnownSHA256: knownSHA,
	})
	if err != nil {
		return recordError(err)
	}
	reqEnv.RunnerID = runnerID

	reply, err := s.callRunnerRPC(ctx, runnerID, reqEnv, 15*time.Second)
	if err != nil {
		return recordError(err)
	}
	if reply.Type == protocol.TypeError {
		var errPayload struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(reply.Payload, &errPayload)
		msg := strings.TrimSpace(errPayload.Error)
		if msg == "" {
			msg = "runner returned error fetching plugin catalog"
		}
		return recordError(errors.New(msg))
	}

	var resp protocol.PluginCatalogFetchResp
	if err := json.Unmarshal(reply.Payload, &resp); err != nil {
		return recordError(err)
	}
	if strings.TrimSpace(resp.Error) != "" {
		return recordError(errors.New(resp.Error))
	}

	if resp.NotModified && existing != nil && existing.HasData {
		s.pluginCatalogCache.mu.Lock()
		ent := s.pluginCatalogCache.entries[src.URL]
		if ent != nil {
			ent.LastCheckedAt = nowMs
			ent.LastFailAt = 0
			ent.LastError = ""
			s.savePluginCatalogCacheToDiskLocked()
			cp := *ent
			cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
			cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
			s.pluginCatalogCache.mu.Unlock()
			return &cp, false, nil
		}
		s.pluginCatalogCache.mu.Unlock()
	}

	var officialItems, communityItems []pluginCatalogItem
	var updatedAt int64

	switch resp.Mode {
	case "catalog_json":
		var decErr error
		officialItems, communityItems, updatedAt, decErr = decodeCatalogPayload(resp.CatalogJSON, src, "", nowMs)
		if decErr != nil {
			return recordError(decErr)
		}
		for i := range officialItems {
			resolveRunnerItemDownloadURL(&officialItems[i], runnerID, resp.BaseDir)
		}
		for i := range communityItems {
			resolveRunnerItemDownloadURL(&communityItems[i], runnerID, resp.BaseDir)
		}
	case "dir_scan":
		officialItems = []pluginCatalogItem{}
		communityItems = make([]pluginCatalogItem, 0, len(resp.Scanned))
		for _, sc := range resp.Scanned {
			m, pErr := appplugin.ParseManifest(sc.ManifestJSON)
			if pErr != nil {
				continue
			}
			it := manifestToCatalogItem(m, runnerCatalogURL(runnerID, sc.Path), sc.Filename, sc.SHA256)
			it.Author = runnerID
			communityItems = append(communityItems, it)
		}
		updatedAt = nowMs / 1000
	default:
		return recordError(fmt.Errorf("unexpected runner catalog response mode %q", resp.Mode))
	}

	s.pluginCatalogCache.mu.Lock()
	if s.pluginCatalogCache.entries == nil {
		s.pluginCatalogCache.entries = make(map[string]*cachedPluginCatalogSource)
	}
	ent := &cachedPluginCatalogSource{
		URL:           src.URL,
		ContentSHA256: resp.ContentHash,
		Official:      officialItems,
		Community:     communityItems,
		UpdatedAt:     updatedAt,
		LastCheckedAt: nowMs,
		LastChangedAt: nowMs,
		LastFailAt:    0,
		LastError:     "",
		HasData:       true,
	}
	s.pluginCatalogCache.entries[src.URL] = ent
	s.savePluginCatalogCacheToDiskLocked()
	cp := *ent
	cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
	cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
	s.pluginCatalogCache.mu.Unlock()
	return &cp, true, nil
}

func (s *Server) fetchCatalogSourceConditional(ctx context.Context, src store.PluginCatalogSource) (entry *cachedPluginCatalogSource, changed bool, err error) {
	s.ensureDiskPluginCatalogLoaded()

	// Coalesce concurrent fetches for the same URL.
	s.pluginCatalogCache.refreshMu.Lock()
	if s.pluginCatalogCache.inFlight == nil {
		s.pluginCatalogCache.inFlight = make(map[string]chan struct{})
	}
	if waitCh, busy := s.pluginCatalogCache.inFlight[src.URL]; busy {
		s.pluginCatalogCache.refreshMu.Unlock()
		select {
		case <-waitCh:
			ent := s.getPluginCatalogCacheEntry(src.URL)
			var lastErr error
			if ent != nil && ent.LastError != "" {
				lastErr = errors.New(ent.LastError)
			}
			return ent, false, lastErr
		case <-ctx.Done():
			return s.getPluginCatalogCacheEntry(src.URL), false, ctx.Err()
		}
	}
	waitCh := make(chan struct{})
	s.pluginCatalogCache.inFlight[src.URL] = waitCh
	s.pluginCatalogCache.refreshMu.Unlock()

	defer func() {
		s.pluginCatalogCache.refreshMu.Lock()
		delete(s.pluginCatalogCache.inFlight, src.URL)
		close(waitCh)
		s.pluginCatalogCache.refreshMu.Unlock()
	}()

	existing := s.getPluginCatalogCacheEntry(src.URL)
	nowMs := time.Now().UnixMilli()

	recordError := func(fetchErr error) (*cachedPluginCatalogSource, bool, error) {
		s.pluginCatalogCache.mu.Lock()
		ent := s.pluginCatalogCache.entries[src.URL]
		if ent == nil {
			ent = &cachedPluginCatalogSource{
				URL:       src.URL,
				Official:  []pluginCatalogItem{},
				Community: []pluginCatalogItem{},
			}
			s.pluginCatalogCache.entries[src.URL] = ent
		}
		ent.LastCheckedAt = nowMs
		ent.LastFailAt = nowMs
		ent.LastError = fetchErr.Error()
		s.savePluginCatalogCacheToDiskLocked()
		cp := *ent
		cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
		cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
		s.pluginCatalogCache.mu.Unlock()
		return &cp, false, fetchErr
	}

	if isLocalCatalogSourceURL(src.URL) {
		return s.fetchLocalCatalogSource(src, existing, nowMs, recordError)
	}
	if isRunnerCatalogSourceURL(src.URL) {
		return s.fetchRunnerCatalogSource(ctx, src, existing, nowMs, recordError)
	}

	reqCtx, cancel := context.WithTimeout(ctx, pluginCatalogFetchTimeout)
	defer cancel()

	req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodGet, src.URL, nil)
	if reqErr != nil {
		return recordError(reqErr)
	}
	req.Header.Set("Accept", "application/json")
	if existing != nil && existing.HasData {
		if existing.ETag != "" {
			req.Header.Set("If-None-Match", existing.ETag)
		}
		if existing.LastModified != "" {
			req.Header.Set("If-Modified-Since", existing.LastModified)
		}
	}

	hc := s.client
	if hc == nil {
		hc = &http.Client{Timeout: pluginCatalogFetchTimeout}
	}
	upResp, doErr := hc.Do(req)
	if doErr != nil {
		return recordError(doErr)
	}
	defer upResp.Body.Close()

	if upResp.StatusCode == http.StatusNotModified && existing != nil && existing.HasData {
		s.pluginCatalogCache.mu.Lock()
		ent := s.pluginCatalogCache.entries[src.URL]
		if ent != nil {
			ent.LastCheckedAt = nowMs
			ent.LastFailAt = 0
			ent.LastError = ""
			if etag := strings.TrimSpace(upResp.Header.Get("ETag")); etag != "" {
				ent.ETag = etag
			}
			if lm := strings.TrimSpace(upResp.Header.Get("Last-Modified")); lm != "" {
				ent.LastModified = lm
			}
			s.savePluginCatalogCacheToDiskLocked()
			cp := *ent
			cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
			cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
			s.pluginCatalogCache.mu.Unlock()
			return &cp, false, nil
		}
		s.pluginCatalogCache.mu.Unlock()
	}

	raw, readErr := io.ReadAll(io.LimitReader(upResp.Body, 4<<20))
	if readErr != nil {
		return recordError(readErr)
	}
	if upResp.StatusCode < 200 || upResp.StatusCode >= 300 {
		return recordError(fmt.Errorf("catalog upstream returned HTTP %d", upResp.StatusCode))
	}

	sumBytes := sha256.Sum256(raw)
	contentHash := hex.EncodeToString(sumBytes[:])
	newETag := strings.TrimSpace(upResp.Header.Get("ETag"))
	newLastMod := strings.TrimSpace(upResp.Header.Get("Last-Modified"))

	// Unchanged payload: keep existing cache untouched and report changed=false.
	if existing != nil && existing.HasData && existing.ContentSHA256 == contentHash {
		s.pluginCatalogCache.mu.Lock()
		ent := s.pluginCatalogCache.entries[src.URL]
		if ent != nil {
			ent.LastCheckedAt = nowMs
			ent.LastFailAt = 0
			ent.LastError = ""
			if newETag != "" {
				ent.ETag = newETag
			}
			if newLastMod != "" {
				ent.LastModified = newLastMod
			}
			s.savePluginCatalogCacheToDiskLocked()
			cp := *ent
			cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
			cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
			s.pluginCatalogCache.mu.Unlock()
			return &cp, false, nil
		}
		s.pluginCatalogCache.mu.Unlock()
	}

	officialItems, communityItems, updatedAt, unmErr := decodeCatalogPayload(raw, src, "", nowMs)
	if unmErr != nil {
		return recordError(unmErr)
	}

	s.pluginCatalogCache.mu.Lock()
	if s.pluginCatalogCache.entries == nil {
		s.pluginCatalogCache.entries = make(map[string]*cachedPluginCatalogSource)
	}
	ent := &cachedPluginCatalogSource{
		URL:           src.URL,
		ETag:          newETag,
		LastModified:  newLastMod,
		ContentSHA256: contentHash,
		Official:      officialItems,
		Community:     communityItems,
		UpdatedAt:     updatedAt,
		LastCheckedAt: nowMs,
		LastChangedAt: nowMs,
		LastFailAt:    0,
		LastError:     "",
		HasData:       true,
	}
	s.pluginCatalogCache.entries[src.URL] = ent
	s.savePluginCatalogCacheToDiskLocked()
	cp := *ent
	cp.Official = append([]pluginCatalogItem(nil), ent.Official...)
	cp.Community = append([]pluginCatalogItem(nil), ent.Community...)
	s.pluginCatalogCache.mu.Unlock()

	return &cp, true, nil
}

// comparePluginVersions compares two dot-separated version strings (e.g. "1.2.10" vs "1.2.2").
// Returns 1 if a > b, -1 if a < b, 0 if equal.
func comparePluginVersions(a, b string) int {
	a = strings.TrimPrefix(strings.TrimSpace(a), "v")
	b = strings.TrimPrefix(strings.TrimSpace(b), "v")
	if a == b {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var sa, sb string
		if i < len(pa) {
			sa = pa[i]
		}
		if i < len(pb) {
			sb = pb[i]
		}
		na, errA := strconv.Atoi(strings.SplitN(sa, "-", 2)[0])
		nb, errB := strconv.Atoi(strings.SplitN(sb, "-", 2)[0])
		if errA == nil && errB == nil {
			if na > nb {
				return 1
			}
			if na < nb {
				return -1
			}
			continue
		}
		if sa > sb {
			return 1
		}
		if sa < sb {
			return -1
		}
	}
	return strings.Compare(a, b)
}

func (s *Server) buildSourceStatuses(sources []store.PluginCatalogSource) []pluginCatalogSourceStatus {
	s.ensureDiskPluginCatalogLoaded()
	out := make([]pluginCatalogSourceStatus, 0, len(sources))
	for _, src := range sources {
		ent := s.getPluginCatalogCacheEntry(src.URL)
		st := pluginCatalogSourceStatus{
			ID:      src.ID,
			Name:    src.Name,
			URL:     src.URL,
			Enabled: src.Enabled,
			Builtin: src.Builtin,
		}
		if ent != nil {
			st.Cached = ent.HasData
			st.ItemCount = len(ent.Official) + len(ent.Community)
			st.LastCheckedAt = ent.LastCheckedAt
			st.LastChangedAt = ent.LastChangedAt
			st.Error = ent.LastError
		}
		out = append(out, st)
	}
	return out
}

func (s *Server) loadMergedPluginCatalog(ctx context.Context, forceRefresh bool) pluginCatalogResponse {
	sources := s.resolvePluginCatalogSources(ctx)
	s.ensureDiskPluginCatalogLoaded()

	installedList, _ := s.store.ListAppPlugins(ctx)
	installedByID := make(map[string]store.AppPluginRecord, len(installedList))
	for _, rec := range installedList {
		installedByID[rec.ID] = rec
	}

	primaryURL := defaultPluginCatalogURL
	for _, src := range sources {
		if src.Enabled {
			primaryURL = src.URL
			break
		}
	}
	if primaryURL == defaultPluginCatalogURL && len(sources) > 0 {
		primaryURL = sources[0].URL
	}

	type fetchOutcome struct {
		entry   *cachedPluginCatalogSource
		changed bool
		fetched bool
		err     error
	}

	outcomes := make([]fetchOutcome, len(sources))
	var wg sync.WaitGroup
	now := time.Now()

	for i, src := range sources {
		if !src.Enabled {
			continue
		}
		cached := s.getPluginCatalogCacheEntry(src.URL)
		needSyncFetch := forceRefresh
		if !needSyncFetch {
			if cached == nil || !cached.HasData {
				// Avoid blocking repeatedly when a cold source just failed within cooldown.
				if cached == nil || cached.LastFailAt == 0 || now.Sub(time.UnixMilli(cached.LastFailAt)) >= pluginCatalogFailCooldown {
					needSyncFetch = true
				}
			} else if cached.LastCheckedAt == 0 || now.Sub(time.UnixMilli(cached.LastCheckedAt)) >= pluginCatalogCacheTTL {
				// Serve cached data immediately and revalidate conditionally in background.
				if cached.LastFailAt == 0 || now.Sub(time.UnixMilli(cached.LastFailAt)) >= pluginCatalogFailCooldown {
					srcCopy := src
					go func() {
						bgCtx, cancel := context.WithTimeout(context.Background(), pluginCatalogFetchTimeout)
						defer cancel()
						_, _, _ = s.fetchCatalogSourceConditional(bgCtx, srcCopy)
					}()
				}
			}
		}

		if needSyncFetch {
			wg.Add(1)
			go func(idx int, sCopy store.PluginCatalogSource) {
				defer wg.Done()
				ent, ch, fErr := s.fetchCatalogSourceConditional(ctx, sCopy)
				outcomes[idx] = fetchOutcome{entry: ent, changed: ch, fetched: true, err: fErr}
			}(i, src)
		} else {
			var lastErr error
			if cached != nil && cached.LastError != "" {
				lastErr = errors.New(cached.LastError)
			}
			outcomes[i] = fetchOutcome{entry: cached, changed: false, fetched: false, err: lastErr}
		}
	}
	wg.Wait()

	officialByID := make(map[string]pluginCatalogItem)
	officialOrder := make([]string, 0)
	communityByID := make(map[string]pluginCatalogItem)
	communityOrder := make([]string, 0)

	var maxUpdatedAt int64
	var errMsgs []string
	anyChanged := false
	anyServedFromCache := false
	enabledCount := 0

	for i, src := range sources {
		if !src.Enabled {
			continue
		}
		enabledCount++
		out := outcomes[i]
		if out.changed {
			anyChanged = true
		}
		if out.entry != nil && out.entry.HasData && !out.changed {
			anyServedFromCache = true
		}
		if out.err != nil {
			errMsgs = append(errMsgs, out.err.Error())
		}
		if out.entry == nil || !out.entry.HasData {
			continue
		}
		if out.entry.UpdatedAt > maxUpdatedAt {
			maxUpdatedAt = out.entry.UpdatedAt
		}

		for _, it := range annotateCatalogItems(out.entry.Official, installedByID, true) {
			it.SourceID = src.ID
			it.SourceName = src.Name
			it.SourceURL = src.URL
			if prev, exists := officialByID[it.ID]; exists {
				cmp := comparePluginVersions(it.Version, prev.Version)
				if cmp > 0 || (cmp == 0 && isDirectCatalogSourceURL(it.SourceURL) && !isDirectCatalogSourceURL(prev.SourceURL)) {
					officialByID[it.ID] = it
				}
			} else {
				officialByID[it.ID] = it
				officialOrder = append(officialOrder, it.ID)
			}
		}
		for _, it := range annotateCatalogItems(out.entry.Community, installedByID, false) {
			it.SourceID = src.ID
			it.SourceName = src.Name
			it.SourceURL = src.URL
			if prev, exists := communityByID[it.ID]; exists {
				cmp := comparePluginVersions(it.Version, prev.Version)
				if cmp > 0 || (cmp == 0 && isDirectCatalogSourceURL(it.SourceURL) && !isDirectCatalogSourceURL(prev.SourceURL)) {
					communityByID[it.ID] = it
				}
			} else {
				communityByID[it.ID] = it
				communityOrder = append(communityOrder, it.ID)
			}
		}
	}

	officialList := make([]pluginCatalogItem, 0, len(officialOrder))
	for _, id := range officialOrder {
		officialList = append(officialList, officialByID[id])
	}
	communityList := make([]pluginCatalogItem, 0, len(communityOrder))
	for _, id := range communityOrder {
		// Avoid duplicating an identical or older item that already exists in official.
		if off, existsInOff := officialByID[id]; existsInOff && comparePluginVersions(communityByID[id].Version, off.Version) <= 0 {
			continue
		}
		communityList = append(communityList, communityByID[id])
	}

	combinedErr := ""
	if len(errMsgs) == 1 && enabledCount == 1 {
		combinedErr = errMsgs[0]
	} else if len(errMsgs) > 0 {
		combinedErr = strings.Join(errMsgs, "; ")
	}

	return pluginCatalogResponse{
		Official:   officialList,
		Community:  communityList,
		UpdatedAt:  maxUpdatedAt,
		SourceURL:  primaryURL,
		Sources:    s.buildSourceStatuses(sources),
		FromCache:  anyServedFromCache && !anyChanged,
		HasUpdates: anyChanged,
		Error:      combinedErr,
	}
}
