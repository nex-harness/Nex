package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/protocol"
)

const (
	defaultTeamBundleMaxBytes   int64 = 100 << 20 // 100 MiB
	defaultTeamArtifactMaxBytes int64 = 512 << 20 // 512 MiB
	defaultTeamBundleTTL              = 24 * time.Hour
	defaultTeamArtifactTTL            = 72 * time.Hour
)

var validTeamObjectIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{4,64}$`)

type teamStoredMeta struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"` // "bundle" | "artifact"
	Name       string `json:"name,omitempty"`
	SubKind    string `json:"sub_kind,omitempty"`
	MimeType   string `json:"mime_type,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	CreatedAt  int64  `json:"created_at"`
	ExpiresAt  int64  `json:"expires_at"`
}

type teamStorage struct {
	rootDir          string
	bundleMaxBytes   int64
	artifactMaxBytes int64
	bundleTTL        time.Duration
	artifactTTL      time.Duration

	mu sync.Mutex
}

func newTeamStorage(dataDir string) *teamStorage {
	root := filepath.Join(dataDir, "teamwork")
	_ = os.MkdirAll(filepath.Join(root, "bundles"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "artifacts"), 0o755)
	return &teamStorage{
		rootDir:          root,
		bundleMaxBytes:   defaultTeamBundleMaxBytes,
		artifactMaxBytes: defaultTeamArtifactMaxBytes,
		bundleTTL:        defaultTeamBundleTTL,
		artifactTTL:      defaultTeamArtifactTTL,
	}
}

func (ts *teamStorage) categoryDir(category string) string {
	return filepath.Join(ts.rootDir, category)
}

func (ts *teamStorage) saveStream(category, idPrefix, name, subKind, mimeType, sessionID string, maxBytes int64, ttl time.Duration, r io.Reader) (*teamStoredMeta, error) {
	if ts == nil {
		return nil, errors.New("team storage not initialized")
	}
	id := idPrefix + "_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	dir := ts.categoryDir(category)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	tmpPath := filepath.Join(dir, id+".tmp")
	binPath := filepath.Join(dir, id+".bin")
	metaPath := filepath.Join(dir, id+".meta.json")

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	limited := io.LimitReader(r, maxBytes+1)
	n, err := io.Copy(io.MultiWriter(f, h), limited)
	if err != nil {
		return nil, err
	}
	if n > maxBytes {
		return nil, fmt.Errorf("payload exceeds maximum size (%d bytes)", maxBytes)
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpPath, binPath); err != nil {
		return nil, err
	}
	cleanupTmp = false

	now := time.Now()
	meta := &teamStoredMeta{
		ID:        id,
		Kind:      strings.TrimSuffix(category, "s"),
		Name:      sanitizeArtifactFilename(name, id),
		SubKind:   subKind,
		MimeType:  mimeType,
		SessionID: sessionID,
		SHA256:    hex.EncodeToString(h.Sum(nil)),
		SizeBytes: n,
		CreatedAt: now.UnixMilli(),
		ExpiresAt: now.Add(ttl).UnixMilli(),
	}
	metaBytes, _ := json.Marshal(meta)
	if err := os.WriteFile(metaPath, metaBytes, 0o600); err != nil {
		_ = os.Remove(binPath)
		return nil, err
	}
	return meta, nil
}

func (ts *teamStorage) loadMetaAndPath(category, id string) (*teamStoredMeta, string, error) {
	if !validTeamObjectIDRe.MatchString(id) {
		return nil, "", errors.New("invalid identifier")
	}
	dir := ts.categoryDir(category)
	binPath := filepath.Join(dir, id+".bin")
	metaPath := filepath.Join(dir, id+".meta.json")

	rawMeta, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, "", err
	}
	var meta teamStoredMeta
	if err := json.Unmarshal(rawMeta, &meta); err != nil {
		return nil, "", err
	}
	if meta.ExpiresAt > 0 && time.Now().UnixMilli() > meta.ExpiresAt {
		_ = os.Remove(binPath)
		_ = os.Remove(metaPath)
		return nil, "", os.ErrNotExist
	}
	if _, err := os.Stat(binPath); err != nil {
		return nil, "", err
	}
	return &meta, binPath, nil
}

func (ts *teamStorage) sweepExpired(now time.Time) int {
	if ts == nil {
		return 0
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	nowMs := now.UnixMilli()
	removed := 0
	for _, cat := range []string{"bundles", "artifacts"} {
		dir := ts.categoryDir(cat)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".meta.json") {
				continue
			}
			metaPath := filepath.Join(dir, ent.Name())
			raw, err := os.ReadFile(metaPath)
			if err != nil {
				continue
			}
			var meta teamStoredMeta
			if json.Unmarshal(raw, &meta) != nil {
				continue
			}
			if meta.ExpiresAt > 0 && nowMs > meta.ExpiresAt {
				id := strings.TrimSuffix(ent.Name(), ".meta.json")
				_ = os.Remove(filepath.Join(dir, id+".bin"))
				_ = os.Remove(metaPath)
				removed++
			}
		}
	}
	return removed
}

func sanitizeArtifactFilename(raw, fallback string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return fallback
	}
	// Strip control chars and quotes for Content-Disposition header safety.
	var b strings.Builder
	for _, r := range base {
		if r < 0x20 || r == '"' || r == '\\' || r == '/' {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return fallback
	}
	return out
}

func isSafeInlineArtifact(name, mimeType string) (bool, string) {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".svg", ".html", ".htm", ".xhtml", ".xml", ".js", ".mjs":
		return false, "application/octet-stream"
	}
	mt := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	if mt == "" && ext != "" {
		mt = strings.ToLower(strings.TrimSpace(strings.Split(mime.TypeByExtension(ext), ";")[0]))
	}
	switch mt {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "application/pdf":
		return true, mt
	default:
		if mt == "" {
			mt = "application/octet-stream"
		}
		return false, mt
	}
}

func (s *Server) handleTeamBundles(w http.ResponseWriter, r *http.Request) {
	if !s.isRunnerBinaryDownloadAuthorized(r.Context(), r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized runner/teamwork token"})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ts := s.teamStore
	if ts == nil {
		writeErr(w, http.StatusInternalServerError, errors.New("team storage unavailable"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, ts.bundleMaxBytes+1024)
	meta, err := ts.saveStream(
		"bundles",
		"bnd",
		r.URL.Query().Get("name"),
		"bundle",
		"application/octet-stream",
		r.URL.Query().Get("session_id"),
		ts.bundleMaxBytes,
		ts.bundleTTL,
		r.Body,
	)
	if err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "exceeds maximum size") || strings.Contains(err.Error(), "request body too large") {
			status = http.StatusRequestEntityTooLarge
		}
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bundle_id":  meta.ID,
		"sha256":     meta.SHA256,
		"size_bytes": meta.SizeBytes,
	})
}

func (s *Server) handleTeamBundleByID(w http.ResponseWriter, r *http.Request) {
	if !s.isRunnerBinaryDownloadAuthorized(r.Context(), r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized runner/teamwork token"})
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/internal/teamwork/bundles/")
	meta, binPath, err := s.teamStore.loadMetaAndPath("bundles", id)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("bundle not found"))
		return
	}
	f, err := os.Open(binPath)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("bundle not found"))
		return
	}
	defer f.Close()

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.bundle"`, meta.ID))
	http.ServeContent(w, r, meta.ID, time.UnixMilli(meta.CreatedAt), f)
}

func (s *Server) handleTeamArtifactsUpload(w http.ResponseWriter, r *http.Request) {
	if !s.isRunnerBinaryDownloadAuthorized(r.Context(), r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized runner/teamwork token"})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ts := s.teamStore
	if ts == nil {
		writeErr(w, http.StatusInternalServerError, errors.New("team storage unavailable"))
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		name = strings.TrimSpace(r.Header.Get("X-Artifact-Name"))
	}
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind == "" {
		kind = "other"
	}
	mimeType := strings.TrimSpace(r.URL.Query().Get("mime"))
	if mimeType == "" {
		mimeType = strings.TrimSpace(r.Header.Get("Content-Type"))
	}
	sessID := strings.TrimSpace(r.URL.Query().Get("session_id"))

	r.Body = http.MaxBytesReader(w, r.Body, ts.artifactMaxBytes+1024)
	meta, err := ts.saveStream(
		"artifacts",
		"art",
		name,
		kind,
		mimeType,
		sessID,
		ts.artifactMaxBytes,
		ts.artifactTTL,
		r.Body,
	)
	if err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "exceeds maximum size") || strings.Contains(err.Error(), "request body too large") {
			status = http.StatusRequestEntityTooLarge
		}
		writeErr(w, status, err)
		return
	}

	writeJSON(w, http.StatusOK, protocol.TeamArtifactRef{
		ArtifactID:  meta.ID,
		Name:        meta.Name,
		Kind:        meta.SubKind,
		MimeType:    meta.MimeType,
		SHA256:      meta.SHA256,
		DownloadURL: "/api/artifacts/" + meta.ID,
		SizeBytes:   meta.SizeBytes,
	})
}

func (s *Server) handleArtifactDownload(w http.ResponseWriter, r *http.Request) {
	if !s.isRunnerBinaryDownloadAuthorized(r.Context(), r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized artifact download"})
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/artifacts/")
	meta, binPath, err := s.teamStore.loadMetaAndPath("artifacts", id)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("artifact not found"))
		return
	}
	f, err := os.Open(binPath)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("artifact not found"))
		return
	}
	defer f.Close()

	inlineSafe, contentType := isSafeInlineArtifact(meta.Name, meta.MimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", contentType)
	disp := "attachment"
	if inlineSafe && r.URL.Query().Get("download") != "1" {
		disp = "inline"
		if contentType == "application/pdf" {
			w.Header().Set("Content-Security-Policy", "sandbox")
		}
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disp, meta.Name))
	http.ServeContent(w, r, meta.Name, time.UnixMilli(meta.CreatedAt), f)
}
