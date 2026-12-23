package appplugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// FSTreeEntry describes a file or directory inside a sandboxed plugin_data scope.
type FSTreeEntry struct {
	Path      string        `json:"path"`
	Name      string        `json:"name"`
	IsDir     bool          `json:"is_dir"`
	Size      int64         `json:"size,omitempty"`
	UpdatedAt int64         `json:"updated_at"`
	Children  []FSTreeEntry `json:"children,omitempty"`
}

// FSFileContent holds read file content and metadata.
type FSFileContent struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Content   string `json:"content"`
	Hash      string `json:"hash"`
	Size      int64  `json:"size"`
	UpdatedAt int64  `json:"updated_at"`
}

// FSScanEntry holds lightweight metadata used by sync and indexing plugins.
type FSScanEntry struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Hash      string `json:"hash"`
	UpdatedAt int64  `json:"updated_at"`
}

// FSSearchHit represents a text search match within a scope.
type FSSearchHit struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

// HTTPRequest describes a host.http request from a plugin.
type HTTPRequest struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      string            `json:"body,omitempty"`
	Username  string            `json:"username,omitempty"`
	Password  string            `json:"password,omitempty"`
	TimeoutMS int               `json:"timeout_ms,omitempty"`
}

// ChannelMediaInfo describes a media file downloaded to the host's temporary channel media store.
type ChannelMediaInfo struct {
	MediaID   string `json:"media_id"`
	Filename  string `json:"filename"`
	MimeType  string `json:"mime_type"`
	SizeBytes int64  `json:"size_bytes"`
}

// HTTPResponse describes the response returned to a plugin.
type HTTPResponse struct {
	Status  int               `json:"status"`
	OK      bool              `json:"ok"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

func (h *Host) dataRoot() string {
	return filepath.Join(h.store.DataDir(), "plugin_data")
}

func (h *Host) resolveAuthorizedScope(m *Manifest, requestedScope string) (string, string, error) {
	scope := strings.TrimSpace(requestedScope)
	if scope == "" {
		scope = m.ID
	}
	if !validPluginIDRe.MatchString(scope) {
		return "", "", fmt.Errorf("appplugin: invalid fs scope %q", scope)
	}
	if scope != m.ID && !m.HasPermission("fs:scope:"+scope) && !m.HasPermission("fs:*") {
		return "", "", fmt.Errorf("appplugin: plugin %q lacks permission fs:scope:%s", m.ID, scope)
	}
	scopeDir := filepath.Join(h.dataRoot(), scope)
	if err := os.MkdirAll(scopeDir, 0o700); err != nil {
		return "", "", err
	}
	return scope, scopeDir, nil
}

func cleanScopeRelPath(relPath string) (string, error) {
	if strings.ContainsRune(relPath, 0) {
		return "", errors.New("appplugin: invalid null byte in path")
	}
	s := strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/")
	s = strings.TrimLeft(s, "/")
	if s == "" {
		return "", errors.New("appplugin: path is required")
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || path.IsAbs(cleaned) {
		return "", errors.New("appplugin: path escapes scope root")
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", fmt.Errorf("appplugin: invalid path segment %q", seg)
		}
	}
	return cleaned, nil
}

func resolveScopedFile(scopeDir, relPath string) (cleanedRel string, absPath string, err error) {
	cleanedRel, err = cleanScopeRelPath(relPath)
	if err != nil {
		return "", "", err
	}
	absPath = filepath.Join(scopeDir, filepath.FromSlash(cleanedRel))
	relCheck, rErr := filepath.Rel(scopeDir, absPath)
	if rErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", "", errors.New("appplugin: path escapes scope root")
	}
	if realRoot, rootErr := filepath.EvalSymlinks(scopeDir); rootErr == nil {
		probe := absPath
		for {
			if realProbe, pErr := filepath.EvalSymlinks(probe); pErr == nil {
				relReal, rrErr := filepath.Rel(realRoot, realProbe)
				if rrErr != nil || relReal == ".." || strings.HasPrefix(relReal, ".."+string(filepath.Separator)) {
					return "", "", errors.New("appplugin: symlink escapes scope root")
				}
				break
			}
			parent := filepath.Dir(probe)
			if parent == probe {
				break
			}
			probe = parent
		}
	}
	return cleanedRel, absPath, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func isIgnoredFSName(name string) bool {
	return name == "" || strings.HasPrefix(name, ".") || name == "Thumbs.db" || strings.HasSuffix(name, ".tmp")
}

func (h *Host) FSListTree(m *Manifest, scope string) ([]FSTreeEntry, error) {
	_, dir, err := h.resolveAuthorizedScope(m, scope)
	if err != nil {
		return nil, err
	}
	return walkFSTreeDir(dir, "")
}

func walkFSTreeDir(absDir, relPrefix string) ([]FSTreeEntry, error) {
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return nil, err
	}
	out := make([]FSTreeEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if isIgnoredFSName(name) {
			continue
		}
		rel := name
		if relPrefix != "" {
			rel = relPrefix + "/" + name
		}
		info, iErr := entry.Info()
		if iErr != nil {
			continue
		}
		if entry.IsDir() {
			children, cErr := walkFSTreeDir(filepath.Join(absDir, name), rel)
			if cErr != nil {
				return nil, cErr
			}
			out = append(out, FSTreeEntry{
				Path:      rel,
				Name:      name,
				IsDir:     true,
				UpdatedAt: info.ModTime().UnixMilli(),
				Children:  children,
			})
		} else {
			out = append(out, FSTreeEntry{
				Path:      rel,
				Name:      name,
				IsDir:     false,
				Size:      info.Size(),
				UpdatedAt: info.ModTime().UnixMilli(),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (h *Host) FSReadFile(m *Manifest, scope, relPath string) (*FSFileContent, error) {
	_, dir, err := h.resolveAuthorizedScope(m, scope)
	if err != nil {
		return nil, err
	}
	cleaned, abs, err := resolveScopedFile(dir, relPath)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	return &FSFileContent{
		Path:      cleaned,
		Name:      path.Base(cleaned),
		Content:   string(data),
		Hash:      sha256Hex(data),
		Size:      info.Size(),
		UpdatedAt: info.ModTime().UnixMilli(),
	}, nil
}

func (h *Host) FSWriteBytes(m *Manifest, scope, relPath string, data []byte) (*FSScanEntry, error) {
	_, dir, err := h.resolveAuthorizedScope(m, scope)
	if err != nil {
		return nil, err
	}
	cleaned, abs, err := resolveScopedFile(dir, relPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, err
	}
	tmp := abs + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, abs); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	updatedAt := time.Now().UnixMilli()
	if info, sErr := os.Stat(abs); sErr == nil {
		updatedAt = info.ModTime().UnixMilli()
	}
	return &FSScanEntry{
		Path:      cleaned,
		Name:      path.Base(cleaned),
		Size:      int64(len(data)),
		Hash:      sha256Hex(data),
		UpdatedAt: updatedAt,
	}, nil
}

func (h *Host) FSCreateFolder(m *Manifest, scope, relPath string) error {
	_, dir, err := h.resolveAuthorizedScope(m, scope)
	if err != nil {
		return err
	}
	_, abs, err := resolveScopedFile(dir, relPath)
	if err != nil {
		return err
	}
	return os.MkdirAll(abs, 0o700)
}

func (h *Host) FSDeletePath(m *Manifest, scope, relPath string) error {
	_, dir, err := h.resolveAuthorizedScope(m, scope)
	if err != nil {
		return err
	}
	_, abs, err := resolveScopedFile(dir, relPath)
	if err != nil {
		return err
	}
	return os.RemoveAll(abs)
}

func (h *Host) FSRenamePath(m *Manifest, scope, oldRel, newRel string) (string, error) {
	_, dir, err := h.resolveAuthorizedScope(m, scope)
	if err != nil {
		return "", err
	}
	_, oldAbs, err := resolveScopedFile(dir, oldRel)
	if err != nil {
		return "", err
	}
	newClean, newAbs, err := resolveScopedFile(dir, newRel)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(newAbs), 0o700); err != nil {
		return "", err
	}
	if err := os.Rename(oldAbs, newAbs); err != nil {
		return "", err
	}
	return newClean, nil
}

func (h *Host) FSScanFiles(m *Manifest, scope string) ([]FSScanEntry, error) {
	_, dir, err := h.resolveAuthorizedScope(m, scope)
	if err != nil {
		return nil, err
	}
	out := make([]FSScanEntry, 0)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := d.Name()
		if p != dir && isIgnoredFSName(name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(dir, p)
		if rErr != nil {
			return nil
		}
		relClean, cErr := cleanScopeRelPath(filepath.ToSlash(rel))
		if cErr != nil {
			return nil
		}
		raw, readErr := os.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		info, _ := d.Info()
		var updatedAt int64
		if info != nil {
			updatedAt = info.ModTime().UnixMilli()
		}
		out = append(out, FSScanEntry{
			Path:      relClean,
			Name:      name,
			Size:      int64(len(raw)),
			Hash:      sha256Hex(raw),
			UpdatedAt: updatedAt,
		})
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Path) < strings.ToLower(out[j].Path)
	})
	return out, err
}

func (h *Host) FSSearch(m *Manifest, scope, query string) ([]FSSearchHit, error) {
	_, dir, err := h.resolveAuthorizedScope(m, scope)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return []FSSearchHit{}, nil
	}
	hits := make([]FSSearchHit, 0)
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if p != dir && isIgnoredFSName(name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(dir, p)
		if rErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if strings.Contains(strings.ToLower(relSlash), q) {
			hits = append(hits, FSSearchHit{Path: relSlash, Name: name, Line: 0, Snippet: relSlash})
			if len(hits) >= 100 {
				return errors.New("limit reached")
			}
		}
		raw, readErr := os.ReadFile(p)
		if readErr != nil || len(raw) > 2*1024*1024 {
			return nil
		}
		lines := strings.Split(string(raw), "\n")
		for idx, line := range lines {
			if strings.Contains(strings.ToLower(line), q) {
				snippet := strings.TrimSpace(line)
				if len(snippet) > 160 {
					snippet = snippet[:160] + "..."
				}
				hits = append(hits, FSSearchHit{Path: relSlash, Name: name, Line: idx + 1, Snippet: snippet})
				if len(hits) >= 100 {
					return errors.New("limit reached")
				}
				break
			}
		}
		return nil
	})
	return hits, nil
}

func checkHTTPPermission(m *Manifest, rawURL string) error {
	return CheckHTTPPermission(m, rawURL)
}

// CheckHTTPPermission validates that manifest m is authorized to access the HTTP/HTTPS host of rawURL.
func CheckHTTPPermission(m *Manifest, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("appplugin: invalid http url %q", rawURL)
	}
	if m.HasPermission("http:*") || m.HasPermission("http:"+u.Host) || m.HasPermission("http:"+u.Hostname()) {
		return nil
	}
	return fmt.Errorf("appplugin: plugin %q lacks permission for http host %q", m.ID, u.Host)
}

// CheckWSPermission validates that manifest m is authorized to open a WebSocket connection to rawURL.
func CheckWSPermission(m *Manifest, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return fmt.Errorf("appplugin: invalid websocket url %q", rawURL)
	}
	if m.HasPermission("ws:*") || m.HasPermission("ws:"+u.Host) || m.HasPermission("ws:"+u.Hostname()) {
		return nil
	}
	return fmt.Errorf("appplugin: plugin %q lacks permission for websocket host %q", m.ID, u.Host)
}

func buildHTTPRequest(ctx context.Context, m *Manifest, req HTTPRequest) (*http.Request, error) {
	if err := checkHTTPPermission(m, req.URL); err != nil {
		return nil, err
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	var bodyReader io.Reader
	if req.Body != "" {
		bodyReader = strings.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, req.URL, bodyReader)
	if err != nil {
		return nil, err
	}
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}
	if req.Username != "" || req.Password != "" {
		httpReq.SetBasicAuth(req.Username, req.Password)
	}
	return httpReq, nil
}

func flattenRespHeaders(hdr http.Header) map[string]string {
	out := make(map[string]string, len(hdr))
	for k, v := range hdr {
		if len(v) > 0 {
			out[strings.ToLower(k)] = v[0]
		}
	}
	return out
}

// HTTPFetch executes an authorized HTTP request on behalf of a plugin.
func (h *Host) HTTPFetch(ctx context.Context, m *Manifest, req HTTPRequest) (*HTTPResponse, error) {
	if req.TimeoutMS > 0 {
		timeout := time.Duration(req.TimeoutMS) * time.Millisecond
		if timeout > 90*time.Second {
			timeout = 90 * time.Second
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	httpReq, err := buildHTTPRequest(ctx, m, req)
	if err != nil {
		return nil, err
	}
	resp, err := h.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return nil, err
	}
	return &HTTPResponse{
		Status:  resp.StatusCode,
		OK:      resp.StatusCode >= 200 && resp.StatusCode < 300,
		Headers: flattenRespHeaders(resp.Header),
		Body:    string(raw),
	}, nil
}

// HTTPDownloadToFS streams an HTTP response directly into a scoped filesystem path.
func (h *Host) HTTPDownloadToFS(ctx context.Context, m *Manifest, scope, relPath string, req HTTPRequest) (map[string]any, error) {
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	httpReq, err := buildHTTPRequest(ctx, m, req)
	if err != nil {
		return nil, err
	}
	resp, err := h.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("appplugin: download %q returned HTTP %d", relPath, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024*1024))
	if err != nil {
		return nil, err
	}
	entry, err := h.FSWriteBytes(m, scope, relPath, data)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":  resp.StatusCode,
		"ok":      true,
		"headers": flattenRespHeaders(resp.Header),
		"hash":    entry.Hash,
		"size":    entry.Size,
		"path":    entry.Path,
	}, nil
}

// HTTPUploadFromFS streams a scoped file directly as an HTTP request body.
func (h *Host) HTTPUploadFromFS(ctx context.Context, m *Manifest, scope, relPath string, req HTTPRequest) (*HTTPResponse, error) {
	if err := checkHTTPPermission(m, req.URL); err != nil {
		return nil, err
	}
	_, dir, err := h.resolveAuthorizedScope(m, scope)
	if err != nil {
		return nil, err
	}
	_, abs, err := resolveScopedFile(dir, relPath)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodPut
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, req.URL, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}
	if req.Username != "" || req.Password != "" {
		httpReq.SetBasicAuth(req.Username, req.Password)
	}
	resp, err := h.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
	return &HTTPResponse{
		Status:  resp.StatusCode,
		OK:      resp.StatusCode >= 200 && resp.StatusCode < 300,
		Headers: flattenRespHeaders(resp.Header),
		Body:    string(bodyBytes),
	}, nil
}

func (h *Host) kvGet(ctx context.Context, m *Manifest, key string) (any, bool, error) {
	if !m.HasPermission("kv") {
		return nil, false, fmt.Errorf("appplugin: plugin %q lacks permission kv", m.ID)
	}
	raw, ok, err := h.store.GetAppPluginKV(ctx, m.ID, key)
	if err != nil || !ok {
		return nil, ok, err
	}
	var decoded any
	if uErr := json.Unmarshal(raw, &decoded); uErr != nil {
		return string(raw), true, nil
	}
	return decoded, true, nil
}

func (h *Host) kvSet(ctx context.Context, m *Manifest, key string, value any) error {
	if !m.HasPermission("kv") {
		return fmt.Errorf("appplugin: plugin %q lacks permission kv", m.ID)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return h.store.SetAppPluginKV(ctx, m.ID, key, raw)
}

func (h *Host) kvDelete(ctx context.Context, m *Manifest, key string) error {
	if !m.HasPermission("kv") {
		return fmt.Errorf("appplugin: plugin %q lacks permission kv", m.ID)
	}
	return h.store.DeleteAppPluginKV(ctx, m.ID, key)
}

func (h *Host) kvList(ctx context.Context, m *Manifest) (map[string]any, error) {
	if !m.HasPermission("kv") {
		return nil, fmt.Errorf("appplugin: plugin %q lacks permission kv", m.ID)
	}
	rawMap, err := h.store.ListAppPluginKV(ctx, m.ID)
	if err != nil {
		return nil, err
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
	return out, nil
}
