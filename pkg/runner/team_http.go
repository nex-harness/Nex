package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"context"

	"github.com/nex-harness/nex/pkg/protocol"
)

func (n *Node) newTeamHTTPClient() *http.Client {
	if n.streamHC != nil {
		return n.streamHC
	}
	if n.hc != nil {
		return n.hc
	}
	return &http.Client{}
}

func (n *Node) attachServerBearerAuth(req *http.Request) {
	if n.cfg.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+n.cfg.AuthToken)
	}
}

// UploadTeamBundle streams a bundle or patch file to Server /api/internal/teamwork/bundles.
func (n *Node) UploadTeamBundle(ctx context.Context, filePath, name, sessionID string) (bundleID, sha256Hex string, sizeBytes int64, err error) {
	origin := serverHTTPOrigin(n.cfg.ServerWSURL)
	if origin == "" {
		return "", "", 0, errors.New("server HTTP origin unavailable")
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "", "", 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", "", 0, err
	}

	q := url.Values{}
	if name != "" {
		q.Set("name", name)
	}
	if sessionID != "" {
		q.Set("session_id", sessionID)
	}
	endpoint := origin + "/api/internal/teamwork/bundles"
	if enc := q.Encode(); enc != "" {
		endpoint += "?" + enc
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, f)
	if err != nil {
		return "", "", 0, err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	n.attachServerBearerAuth(req)

	resp, err := n.newTeamHTTPClient().Do(req)
	if err != nil {
		return "", "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", "", 0, fmt.Errorf("upload bundle HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawErr)))
	}
	var out struct {
		BundleID  string `json:"bundle_id"`
		SHA256    string `json:"sha256"`
		SizeBytes int64  `json:"size_bytes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", 0, err
	}
	if out.BundleID == "" {
		return "", "", 0, errors.New("server returned empty bundle_id")
	}
	return out.BundleID, out.SHA256, out.SizeBytes, nil
}

// DownloadTeamBundle downloads a bundle or patch file from Server /api/internal/teamwork/bundles/{id} to destPath.
func (n *Node) DownloadTeamBundle(ctx context.Context, bundleID, destPath string) error {
	origin := serverHTTPOrigin(n.cfg.ServerWSURL)
	if origin == "" {
		return errors.New("server HTTP origin unavailable")
	}
	endpoint := origin + "/api/internal/teamwork/bundles/" + url.PathEscape(bundleID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	n.attachServerBearerAuth(req)

	resp, err := n.newTeamHTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("download bundle HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawErr)))
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, resp.Body)
	return err
}

// UploadTeamArtifact uploads a workspace artifact file to Server /api/internal/teamwork/artifacts.
func (n *Node) UploadTeamArtifact(ctx context.Context, filePath, name, kind, sessionID string) (protocol.TeamArtifactRef, error) {
	origin := serverHTTPOrigin(n.cfg.ServerWSURL)
	if origin == "" {
		return protocol.TeamArtifactRef{}, errors.New("server HTTP origin unavailable")
	}
	f, err := os.Open(filePath)
	if err != nil {
		return protocol.TeamArtifactRef{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return protocol.TeamArtifactRef{}, err
	}

	if strings.TrimSpace(name) == "" {
		name = filepath.Base(filePath)
	}
	if strings.TrimSpace(kind) == "" {
		kind = "other"
	}
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	q := url.Values{}
	q.Set("name", name)
	q.Set("kind", kind)
	q.Set("mime", mimeType)
	if sessionID != "" {
		q.Set("session_id", sessionID)
	}
	endpoint := origin + "/api/internal/teamwork/artifacts?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, f)
	if err != nil {
		return protocol.TeamArtifactRef{}, err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", mimeType)
	n.attachServerBearerAuth(req)

	resp, err := n.newTeamHTTPClient().Do(req)
	if err != nil {
		return protocol.TeamArtifactRef{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return protocol.TeamArtifactRef{}, fmt.Errorf("upload artifact HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawErr)))
	}
	var ref protocol.TeamArtifactRef
	if err := json.NewDecoder(resp.Body).Decode(&ref); err != nil {
		return protocol.TeamArtifactRef{}, err
	}
	return ref, nil
}
