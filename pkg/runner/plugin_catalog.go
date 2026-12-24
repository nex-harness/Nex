package runner

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nex-harness/nex/pkg/protocol"
)

const (
	maxRunnerCatalogJSONBytes  = 4 << 20
	maxRunnerPluginBundleBytes = 10 << 20
)

func expandRunnerLocalPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("path is required")
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", errors.New("cannot resolve home directory on runner")
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}
	cleaned := filepath.Clean(p)
	if !filepath.IsAbs(cleaned) {
		return "", errors.New("plugin source path on runner must be absolute or start with ~/")
	}
	return cleaned, nil
}

func isRunnerPathWithinDir(rootDir, targetPath string) bool {
	rel, err := filepath.Rel(filepath.Clean(rootDir), filepath.Clean(targetPath))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func readRunnerArchiveManifestBytes(archivePath string) ([]byte, string, error) {
	info, err := os.Stat(archivePath)
	if err != nil {
		return nil, "", err
	}
	if info.Size() > maxRunnerPluginBundleBytes {
		return nil, "", fmt.Errorf("archive exceeds %dMB limit", maxRunnerPluginBundleBytes>>20)
	}
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	shaHex := hex.EncodeToString(sum[:])

	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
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
	return mBytes, shaHex, nil
}

func scanRunnerPluginDir(dir string) ([]protocol.PluginCatalogScannedItem, string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	items := make([]protocol.PluginCatalogScannedItem, 0)
	h := sha256.New()
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		if !ent.IsDir() && strings.HasSuffix(strings.ToLower(name), ".nexapp") {
			mBytes, shaHex, mErr := readRunnerArchiveManifestBytes(full)
			if mErr != nil || !json.Valid(mBytes) {
				continue
			}
			items = append(items, protocol.PluginCatalogScannedItem{
				ManifestJSON: json.RawMessage(mBytes),
				Path:         full,
				Filename:     name,
				SHA256:       shaHex,
			})
			_, _ = io.WriteString(h, "archive:"+name+":"+shaHex+"\n")
			continue
		}
		if ent.IsDir() {
			mPath := filepath.Join(full, "manifest.json")
			mBytes, rErr := os.ReadFile(mPath)
			if rErr != nil || !json.Valid(mBytes) {
				continue
			}
			mSum := sha256.Sum256(mBytes)
			items = append(items, protocol.PluginCatalogScannedItem{
				ManifestJSON: json.RawMessage(mBytes),
				Path:         full,
			})
			_, _ = io.WriteString(h, "dir:"+name+":"+hex.EncodeToString(mSum[:])+"\n")
		}
	}
	return items, hex.EncodeToString(h.Sum(nil)), nil
}

func zipRunnerPluginDir(dir string) ([]byte, error) {
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		return nil, fmt.Errorf("plugin directory missing manifest.json: %w", err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	var totalBytes int64
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return nil
		}
		base := d.Name()
		if d.IsDir() {
			if base == ".git" || base == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if base == ".DS_Store" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		totalBytes += info.Size()
		if totalBytes > maxRunnerPluginBundleBytes {
			return fmt.Errorf("plugin directory exceeds %dMB limit", maxRunnerPluginBundleBytes>>20)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		fw, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		_, err = fw.Write(raw)
		return err
	})
	if err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if int64(buf.Len()) > maxRunnerPluginBundleBytes {
		return nil, fmt.Errorf("packed plugin archive exceeds %dMB limit", maxRunnerPluginBundleBytes>>20)
	}
	return buf.Bytes(), nil
}

func (n *Node) handlePluginCatalogFetch(ctx context.Context, env protocol.Envelope) {
	sendResp := func(resp protocol.PluginCatalogFetchResp) {
		reply, _ := protocol.NewEnvelope(protocol.TypePluginCatalogFetch, resp)
		reply.ReplyTo = env.ID
		_ = n.sendEnvelope(ctx, reply)
	}

	var req protocol.PluginCatalogFetchReq
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		sendResp(protocol.PluginCatalogFetchResp{Error: err.Error()})
		return
	}
	localPath, err := expandRunnerLocalPath(req.Path)
	if err != nil {
		sendResp(protocol.PluginCatalogFetchResp{Error: err.Error()})
		return
	}
	info, err := os.Stat(localPath)
	if err != nil {
		sendResp(protocol.PluginCatalogFetchResp{Error: err.Error()})
		return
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

	if indexFilePath != "" {
		st, sErr := os.Stat(indexFilePath)
		if sErr != nil {
			sendResp(protocol.PluginCatalogFetchResp{Error: sErr.Error()})
			return
		}
		if st.Size() > maxRunnerCatalogJSONBytes {
			sendResp(protocol.PluginCatalogFetchResp{Error: "catalog json exceeds 4MB limit"})
			return
		}
		raw, rErr := os.ReadFile(indexFilePath)
		if rErr != nil {
			sendResp(protocol.PluginCatalogFetchResp{Error: rErr.Error()})
			return
		}
		if !json.Valid(raw) {
			sendResp(protocol.PluginCatalogFetchResp{Error: "catalog file is not valid JSON"})
			return
		}
		sum := sha256.Sum256(raw)
		contentHash := hex.EncodeToString(sum[:])
		baseDir := filepath.Dir(indexFilePath)
		if req.KnownSHA256 != "" && req.KnownSHA256 == contentHash {
			sendResp(protocol.PluginCatalogFetchResp{
				NotModified: true,
				ContentHash: contentHash,
				Mode:        "catalog_json",
				BaseDir:     baseDir,
			})
			return
		}
		sendResp(protocol.PluginCatalogFetchResp{
			ContentHash: contentHash,
			Mode:        "catalog_json",
			BaseDir:     baseDir,
			CatalogJSON: json.RawMessage(raw),
		})
		return
	}

	// Auto-scan directory (or <dir>/plugins if repo root has plugins/).
	scanned, hash, scanErr := scanRunnerPluginDir(localPath)
	if scanErr != nil {
		sendResp(protocol.PluginCatalogFetchResp{Error: scanErr.Error()})
		return
	}
	baseDir := localPath
	if len(scanned) == 0 {
		pluginsSub := filepath.Join(localPath, "plugins")
		if st, sErr := os.Stat(pluginsSub); sErr == nil && st.IsDir() {
			if subItems, subHash, subErr := scanRunnerPluginDir(pluginsSub); subErr == nil && len(subItems) > 0 {
				scanned = subItems
				hash = subHash
				baseDir = pluginsSub
			}
		}
	}
	if req.KnownSHA256 != "" && req.KnownSHA256 == hash {
		sendResp(protocol.PluginCatalogFetchResp{
			NotModified: true,
			ContentHash: hash,
			Mode:        "dir_scan",
			BaseDir:     baseDir,
		})
		return
	}
	sendResp(protocol.PluginCatalogFetchResp{
		ContentHash: hash,
		Mode:        "dir_scan",
		BaseDir:     baseDir,
		Scanned:     scanned,
	})
}

func (n *Node) handlePluginBundleFetch(ctx context.Context, env protocol.Envelope) {
	sendResp := func(resp protocol.PluginBundleFetchResp) {
		reply, _ := protocol.NewEnvelope(protocol.TypePluginBundleFetch, resp)
		reply.ReplyTo = env.ID
		_ = n.sendEnvelope(ctx, reply)
	}

	var req protocol.PluginBundleFetchReq
	if err := json.Unmarshal(env.Payload, &req); err != nil {
		sendResp(protocol.PluginBundleFetchResp{Error: err.Error()})
		return
	}
	targetPath, err := expandRunnerLocalPath(req.Path)
	if err != nil {
		sendResp(protocol.PluginBundleFetchResp{Error: err.Error()})
		return
	}
	rootPath, err := expandRunnerLocalPath(req.RootPath)
	if err != nil {
		sendResp(protocol.PluginBundleFetchResp{Error: "root_path is required"})
		return
	}
	rootDir := rootPath
	if rInfo, rErr := os.Stat(rootPath); rErr == nil && !rInfo.IsDir() {
		rootDir = filepath.Dir(rootPath)
	}
	if !isRunnerPathWithinDir(rootDir, targetPath) {
		sendResp(protocol.PluginBundleFetchResp{Error: "requested plugin path is outside configured catalog source root"})
		return
	}
	// Guard against symlink escape when both paths resolve on disk.
	if realRoot, err1 := filepath.EvalSymlinks(rootDir); err1 == nil {
		if realTarget, err2 := filepath.EvalSymlinks(targetPath); err2 == nil {
			if !isRunnerPathWithinDir(realRoot, realTarget) {
				sendResp(protocol.PluginBundleFetchResp{Error: "requested plugin path escapes catalog source root via symlink"})
				return
			}
		}
	}

	info, err := os.Stat(targetPath)
	if err != nil {
		sendResp(protocol.PluginBundleFetchResp{Error: err.Error()})
		return
	}

	var archiveBytes []byte
	var filename string
	if info.IsDir() {
		archiveBytes, err = zipRunnerPluginDir(targetPath)
		if err != nil {
			sendResp(protocol.PluginBundleFetchResp{Error: err.Error()})
			return
		}
		filename = filepath.Base(targetPath) + ".nexapp"
	} else {
		if info.Size() > maxRunnerPluginBundleBytes {
			sendResp(protocol.PluginBundleFetchResp{Error: fmt.Sprintf("plugin archive exceeds %dMB limit", maxRunnerPluginBundleBytes>>20)})
			return
		}
		archiveBytes, err = os.ReadFile(targetPath)
		if err != nil {
			sendResp(protocol.PluginBundleFetchResp{Error: err.Error()})
			return
		}
		filename = filepath.Base(targetPath)
	}

	sum := sha256.Sum256(archiveBytes)
	sendResp(protocol.PluginBundleFetchResp{
		Filename:   filename,
		ArchiveB64: base64.StdEncoding.EncodeToString(archiveBytes),
		SHA256:     hex.EncodeToString(sum[:]),
	})
}
