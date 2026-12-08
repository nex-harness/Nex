package server

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/remote"
	"github.com/nex-harness/nex/pkg/store"
)

const (
	backupFormatV1         = "nex.backup.v1"
	backupEncMagic         = "NEXENC1\x00"
	backupKDFName          = "pbkdf2-sha256"
	backupKDFIterations    = 200_000
	backupCipherName       = "aes-256-gcm"
	backupEncChunkSize     = 1 << 20 // 1 MiB streaming chunks
	maxBackupUploadBytes   = 2 << 30 // 2 GiB upload cap
	maxBackupExtractBytes  = 8 << 30 // 8 GiB total extracted cap
	maxBackupManifestBytes = 1 << 20
)

// Machine-readable error codes for backup import/export so the UI can localize messages.
const (
	backupErrPasswordRequired = "backup_password_required"
	backupErrWrongPassword    = "backup_wrong_password"
	backupErrInvalidArchive   = "backup_invalid_archive"
	backupErrBusy             = "backup_busy"
)

type backupManifest struct {
	Format        string         `json:"format"`
	CreatedAt     int64          `json:"created_at"`
	ServerVersion string         `json:"server_version,omitempty"`
	Encrypted     bool           `json:"encrypted"`
	KDF           string         `json:"kdf,omitempty"`
	Iterations    int            `json:"iterations,omitempty"`
	Cipher        string         `json:"cipher,omitempty"`
	Salt          string         `json:"salt,omitempty"`
	ChunkSize     int            `json:"chunk_size,omitempty"`
	Includes      backupIncludes `json:"includes"`
}

type backupIncludes struct {
	Config   bool `json:"config"`
	Sessions bool `json:"sessions"`
	Archives bool `json:"archives"`
	Blobs    bool `json:"blobs"`
	VaultKey bool `json:"vault_key"`
}

func (s *Server) handleStorageUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	usage, err := s.store.ComputeStorageUsage(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

type runnerOptimizeStatus struct {
	RunnerID string                       `json:"runner_id"`
	Result   *store.StorageOptimizeResult `json:"result,omitempty"`
	Error    string                       `json:"error,omitempty"`
}

func (s *Server) handleStorageOptimize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.backupMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "Another storage or backup operation is already in progress",
			"code":  backupErrBusy,
		})
		return
	}
	defer s.backupMu.Unlock()

	var body struct {
		IncludeRunners *bool `json:"include_runners"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body)
	}
	includeRunners := true
	if body.IncludeRunners != nil {
		includeRunners = *body.IncludeRunners
	}

	serverRes, err := s.store.OptimizeStorage(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	var runnerStatuses []runnerOptimizeStatus
	if includeRunners {
		s.mu.RLock()
		runnerIDs := make([]string, 0, len(s.runners))
		for id := range s.runners {
			runnerIDs = append(runnerIDs, id)
		}
		s.mu.RUnlock()

		for _, rid := range runnerIDs {
			reqEnv, _ := protocol.NewEnvelope(protocol.TypeStorageOptimize, map[string]any{})
			resp, rpcErr := s.callRunnerRPC(r.Context(), rid, reqEnv, 5*time.Minute)
			if rpcErr != nil {
				runnerStatuses = append(runnerStatuses, runnerOptimizeStatus{
					RunnerID: rid,
					Error:    rpcErr.Error(),
				})
				continue
			}
			var reply protocol.StorageOptimizeReplyPayload
			if uErr := json.Unmarshal(resp.Payload, &reply); uErr != nil {
				runnerStatuses = append(runnerStatuses, runnerOptimizeStatus{
					RunnerID: rid,
					Error:    uErr.Error(),
				})
				continue
			}
			runnerStatuses = append(runnerStatuses, runnerOptimizeStatus{
				RunnerID: rid,
				Result:   reply.Result,
				Error:    reply.Error,
			})
		}
	}

	usage, _ := s.store.ComputeStorageUsage(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"server":  serverRes,
		"runners": runnerStatuses,
		"usage":   usage,
	})
}

func (s *Server) handleBackupExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Password     string `json:"password"`
		IncludeBlobs *bool  `json:"include_blobs"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	includeBlobs := true
	if body.IncludeBlobs != nil {
		includeBlobs = *body.IncludeBlobs
	}

	if !s.backupMu.TryLock() {
		writeErrCode(w, http.StatusConflict, backupErrBusy, "another backup or restore operation is in progress")
		return
	}
	defer s.backupMu.Unlock()

	tmpDir, err := os.MkdirTemp("", "nex-backup-export-*")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer os.RemoveAll(tmpDir)

	archivePath, err := s.buildBackupArchive(r.Context(), tmpDir, body.Password, includeBlobs)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	f, err := os.Open(archivePath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	filename := fmt.Sprintf("nex-backup-%s.tar.gz", time.Now().UTC().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", fi.Size()))
	if body.Password != "" {
		w.Header().Set("X-Backup-Encrypted", "true")
	} else {
		w.Header().Set("X-Backup-Encrypted", "false")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func (s *Server) buildBackupArchive(ctx context.Context, tmpDir, password string, includeBlobs bool) (string, error) {
	snapDir := filepath.Join(tmpDir, "snap")
	if err := s.store.SnapshotTo(ctx, snapDir); err != nil {
		return "", err
	}

	dataDir := s.store.DataDir()
	vaultPath := filepath.Join(dataDir, "vault.key")
	hasVault := false
	if fi, err := os.Stat(vaultPath); err == nil && !fi.IsDir() {
		hasVault = true
	}

	blobsDir := filepath.Join(dataDir, "blobs")
	hasBlobsDir := false
	if includeBlobs {
		if fi, err := os.Stat(blobsDir); err == nil && fi.IsDir() {
			hasBlobsDir = true
		}
	}

	includes := backupIncludes{
		Config:   true,
		Sessions: true,
		Archives: true,
		Blobs:    includeBlobs,
		VaultKey: hasVault,
	}

	innerPath := filepath.Join(tmpDir, "inner.tar.gz")
	innerManifest := backupManifest{
		Format:        backupFormatV1,
		CreatedAt:     time.Now().UnixMilli(),
		ServerVersion: s.cfg.Version,
		Encrypted:     false,
		Includes:      includes,
	}
	if err := writePlainBackupTarGz(innerPath, innerManifest, snapDir, vaultPath, hasVault, blobsDir, hasBlobsDir); err != nil {
		return "", err
	}

	if password == "" {
		return innerPath, nil
	}

	// Encrypt the inner compressed tar.gz into payload.enc and wrap it in an outer .tar.gz
	// with a readable manifest.json so the exported file is always a valid .tar.gz archive.
	encPath := filepath.Join(tmpDir, "payload.enc")
	salt, err := encryptFileChunked(innerPath, encPath, password)
	if err != nil {
		return "", err
	}

	outerPath := filepath.Join(tmpDir, "outer.tar.gz")
	outerManifest := backupManifest{
		Format:        backupFormatV1,
		CreatedAt:     innerManifest.CreatedAt,
		ServerVersion: s.cfg.Version,
		Encrypted:     true,
		KDF:           backupKDFName,
		Iterations:    backupKDFIterations,
		Cipher:        backupCipherName,
		Salt:          base64.StdEncoding.EncodeToString(salt),
		ChunkSize:     backupEncChunkSize,
		Includes:      includes,
	}
	if err := writeEncryptedWrapperTarGz(outerPath, outerManifest, encPath); err != nil {
		return "", err
	}
	return outerPath, nil
}

func writePlainBackupTarGz(outPath string, manifest backupManifest, snapDir, vaultPath string, hasVault bool, blobsDir string, hasBlobs bool) error {
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := tarAddBytes(tw, "manifest.json", manifestBytes, 0o600); err != nil {
		return err
	}
	if err := tarAddFile(tw, "main.db", filepath.Join(snapDir, "main.db"), 0o600); err != nil {
		return err
	}
	if err := tarAddFile(tw, "archive.db", filepath.Join(snapDir, "archive.db"), 0o600); err != nil {
		return err
	}
	if hasVault {
		if err := tarAddFile(tw, "vault.key", vaultPath, 0o600); err != nil {
			return err
		}
	}
	if hasBlobs {
		err = filepath.WalkDir(blobsDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			rel, relErr := filepath.Rel(blobsDir, path)
			if relErr != nil {
				return relErr
			}
			tarName := "blobs/" + filepath.ToSlash(rel)
			return tarAddFile(tw, tarName, path, 0o600)
		})
		if err != nil {
			return err
		}
	}

	if err := tw.Close(); err != nil {
		return err
	}
	if err := gw.Close(); err != nil {
		return err
	}
	return f.Close()
}

func writeEncryptedWrapperTarGz(outPath string, manifest backupManifest, encPath string) error {
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	// Inner payload is already compressed and encrypted, so use NoCompression on outer gzip wrapper.
	gw, err := gzip.NewWriterLevel(f, gzip.NoCompression)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gw)

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := tarAddBytes(tw, "manifest.json", manifestBytes, 0o600); err != nil {
		return err
	}
	if err := tarAddFile(tw, "payload.enc", encPath, 0o600); err != nil {
		return err
	}

	if err := tw.Close(); err != nil {
		return err
	}
	if err := gw.Close(); err != nil {
		return err
	}
	return f.Close()
}

func tarAddBytes(tw *tar.Writer, name string, data []byte, mode int64) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    mode,
		Size:    int64(len(data)),
		ModTime: time.Now(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

func tarAddFile(tw *tar.Writer, tarName, diskPath string, mode int64) error {
	f, err := os.Open(diskPath)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:    tarName,
		Mode:    mode,
		Size:    fi.Size(),
		ModTime: fi.ModTime(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

// encryptFileChunked encrypts srcPath into dstPath using PBKDF2-HMAC-SHA256 + chunked AES-256-GCM.
// Wire format:
//
//	magic (8 bytes "NEXENC1\0") || salt (16 bytes) || iterations (uint32 BE) ||
//	chunk_size (uint32 BE) || base_nonce (8 bytes) ||
//	repeated [ uint32 BE ct_len || ciphertext (with 16-byte GCM tag) ]
func encryptFileChunked(srcPath, dstPath, password string) ([]byte, error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return nil, err
	}
	defer in.Close()

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer out.Close()

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	baseNonce := make([]byte, 8)
	if _, err := rand.Read(baseNonce); err != nil {
		return nil, err
	}
	key := pbkdf2SHA256([]byte(password), salt, backupKDFIterations, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	bw := bufio.NewWriterSize(out, 256*1024)
	var header [8 + 16 + 4 + 4 + 8]byte
	copy(header[0:8], backupEncMagic)
	copy(header[8:24], salt)
	binary.BigEndian.PutUint32(header[24:28], uint32(backupKDFIterations))
	binary.BigEndian.PutUint32(header[28:32], uint32(backupEncChunkSize))
	copy(header[32:40], baseNonce)
	if _, err := bw.Write(header[:]); err != nil {
		return nil, err
	}

	buf := make([]byte, backupEncChunkSize)
	var nonce [12]byte
	copy(nonce[0:8], baseNonce)
	var aad [13]byte
	copy(aad[0:8], backupEncMagic)
	var lenBuf [4]byte

	var chunkIdx uint32
	for {
		n, readErr := io.ReadFull(in, buf)
		isFinal := readErr == io.EOF || readErr == io.ErrUnexpectedEOF
		if readErr != nil && !isFinal {
			return nil, readErr
		}
		if n == 0 && chunkIdx > 0 && readErr == io.EOF {
			// Write a 0-byte final authenticated frame so truncation of trailing chunks is always detected.
		}
		binary.BigEndian.PutUint32(nonce[8:12], chunkIdx)
		binary.BigEndian.PutUint32(aad[8:12], chunkIdx)
		if isFinal {
			aad[12] = 1
		} else {
			aad[12] = 0
		}
		ct := gcm.Seal(nil, nonce[:], buf[:n], aad[:])
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ct)))
		if _, err := bw.Write(lenBuf[:]); err != nil {
			return nil, err
		}
		if _, err := bw.Write(ct); err != nil {
			return nil, err
		}
		chunkIdx++
		if isFinal {
			break
		}
	}

	if err := bw.Flush(); err != nil {
		return nil, err
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	return salt, nil
}

var errBackupDecryptFailed = errors.New("incorrect backup password or corrupted encrypted payload")

func decryptFileChunked(srcPath, dstPath, password string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	br := bufio.NewReaderSize(in, 256*1024)
	var header [40]byte
	if _, err := io.ReadFull(br, header[:]); err != nil {
		return errBackupDecryptFailed
	}
	if string(header[0:8]) != backupEncMagic {
		return errBackupDecryptFailed
	}
	salt := header[8:24]
	iterations := int(binary.BigEndian.Uint32(header[24:28]))
	chunkSize := int(binary.BigEndian.Uint32(header[28:32]))
	baseNonce := header[32:40]
	if iterations < 10_000 || iterations > 2_000_000 || chunkSize <= 0 || chunkSize > 16<<20 {
		return errBackupDecryptFailed
	}

	key := pbkdf2SHA256([]byte(password), salt, iterations, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	bw := bufio.NewWriterSize(out, 256*1024)

	var nonce [12]byte
	copy(nonce[0:8], baseNonce)
	var aad [13]byte
	copy(aad[0:8], backupEncMagic)
	var lenBuf [4]byte

	maxCT := chunkSize + gcm.Overhead()
	var chunkIdx uint32
	sawFinal := false

	for {
		_, err := io.ReadFull(br, lenBuf[:])
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errBackupDecryptFailed
		}
		ctLen := int(binary.BigEndian.Uint32(lenBuf[:]))
		if ctLen < gcm.Overhead() || ctLen > maxCT {
			return errBackupDecryptFailed
		}
		ct := make([]byte, ctLen)
		if _, err := io.ReadFull(br, ct); err != nil {
			return errBackupDecryptFailed
		}

		binary.BigEndian.PutUint32(nonce[8:12], chunkIdx)
		binary.BigEndian.PutUint32(aad[8:12], chunkIdx)

		// Try non-final AAD first; if that fails, try final AAD (flag=1).
		aad[12] = 0
		plain, openErr := gcm.Open(nil, nonce[:], ct, aad[:])
		if openErr != nil {
			aad[12] = 1
			plain, openErr = gcm.Open(nil, nonce[:], ct, aad[:])
			if openErr != nil {
				return errBackupDecryptFailed
			}
			sawFinal = true
		}
		if len(plain) > 0 {
			if _, err := bw.Write(plain); err != nil {
				return err
			}
		}
		chunkIdx++
		if sawFinal {
			// Ensure there is no unauthenticated trailing garbage after the final chunk.
			var extra [1]byte
			if n, rErr := br.Read(extra[:]); n > 0 || (rErr != nil && !errors.Is(rErr, io.EOF)) {
				return errBackupDecryptFailed
			}
			break
		}
	}

	if !sawFinal {
		return errBackupDecryptFailed
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	return out.Close()
}

func (s *Server) handleBackupImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.backupMu.TryLock() {
		writeErrCode(w, http.StatusConflict, backupErrBusy, "another backup or restore operation is in progress")
		return
	}
	defer s.backupMu.Unlock()

	r.Body = http.MaxBytesReader(w, r.Body, maxBackupUploadBytes)

	tmpDir, err := os.MkdirTemp("", "nex-backup-import-*")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	defer os.RemoveAll(tmpDir)

	uploadPath := filepath.Join(tmpDir, "upload.tar.gz")
	var password string

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		mr, err := r.MultipartReader()
		if err != nil {
			writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, "invalid multipart upload: "+err.Error())
			return
		}
		gotFile := false
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, "failed reading upload: "+err.Error())
				return
			}
			switch part.FormName() {
			case "password":
				b, _ := io.ReadAll(io.LimitReader(part, 4096))
				password = string(b)
			case "file":
				f, cErr := os.OpenFile(uploadPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
				if cErr != nil {
					_ = part.Close()
					writeErr(w, http.StatusInternalServerError, cErr)
					return
				}
				_, copyErr := io.Copy(f, part)
				closeErr := f.Close()
				if copyErr != nil || closeErr != nil {
					_ = part.Close()
					writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, "failed saving upload")
					return
				}
				gotFile = true
			}
			_ = part.Close()
		}
		if !gotFile {
			writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, "missing backup file")
			return
		}
	} else {
		password = r.Header.Get("X-Backup-Password")
		f, cErr := os.OpenFile(uploadPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if cErr != nil {
			writeErr(w, http.StatusInternalServerError, cErr)
			return
		}
		_, copyErr := io.Copy(f, r.Body)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, "failed saving backup archive")
			return
		}
	}

	outerExtractDir := filepath.Join(tmpDir, "outer")
	manifest, err := extractBackupTarGz(uploadPath, outerExtractDir, true)
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, err.Error())
		return
	}

	stagedDir := outerExtractDir
	wasEncrypted := manifest.Encrypted
	if manifest.Encrypted {
		if password == "" {
			writeErrCode(w, http.StatusBadRequest, backupErrPasswordRequired, "this backup is encrypted; enter its password to import")
			return
		}
		encPath := filepath.Join(outerExtractDir, "payload.enc")
		if _, err := os.Stat(encPath); err != nil {
			writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, "encrypted backup is missing payload.enc")
			return
		}
		decryptedTarGz := filepath.Join(tmpDir, "decrypted.tar.gz")
		if err := decryptFileChunked(encPath, decryptedTarGz, password); err != nil {
			writeErrCode(w, http.StatusBadRequest, backupErrWrongPassword, err.Error())
			return
		}
		innerExtractDir := filepath.Join(tmpDir, "inner")
		innerManifest, err := extractBackupTarGz(decryptedTarGz, innerExtractDir, false)
		if err != nil {
			writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, "decrypted archive invalid: "+err.Error())
			return
		}
		if innerManifest.Encrypted {
			writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, "nested encrypted backup is not supported")
			return
		}
		stagedDir = innerExtractDir
	}

	if err := s.store.RestoreFromSnapshot(r.Context(), stagedDir); err != nil {
		writeErrCode(w, http.StatusBadRequest, backupErrInvalidArchive, err.Error())
		return
	}

	// Reconcile server runtime state against the newly restored database.
	s.reconcileAfterRestore(r.Context())

	// Report whether the caller's existing token is still valid after restore.
	authEnabled, authOK := s.isRequestAuthenticated(r.Context(), r)
	usage, _ := s.store.ComputeStorageUsage(r.Context())

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"encrypted":       wasEncrypted,
		"auth_enabled":    authEnabled,
		"reauth_required": authEnabled && !authOK,
		"storage":         usage,
	})
}

func (s *Server) reconcileAfterRestore(ctx context.Context) {
	// 1. Reload Remote Access config into HostManager.
	if s.remoteMgr != nil {
		rcfg := remote.DefaultHostConfig()
		if rawCfg, err := s.store.GetRemoteHostConfigJSON(ctx); err == nil && strings.TrimSpace(rawCfg) != "" {
			_ = json.Unmarshal([]byte(rawCfg), &rcfg)
		}
		s.remoteMgr.ApplyConfig(rcfg)
	}

	// 2. Reconcile desktop LAN listener with restored settings & password strength.
	if s.cfg.LANAccessSupported {
		cfg := s.loadLANAccessConfig(ctx)
		auth := s.loadWebAuthConfig(ctx)
		if cfg.Enabled && strings.TrimSpace(auth.PasswordHash) != "" && auth.PasswordStrong {
			_ = s.startLANListener(cfg.Port)
		} else {
			s.stopLANListener()
		}
	}

	// 3. Mirror restored global instructions to disk (best-effort) if non-empty.
	if prefs, err := s.store.GetUserPreferences(ctx); err == nil && strings.TrimSpace(prefs.GlobalInstructions) != "" {
		path := globalInstructionsPath()
		if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr == nil {
			_ = os.WriteFile(path, []byte(prefs.GlobalInstructions), 0o600)
		}
	}

	// 4. Push restored config snapshot to any currently online runners.
	s.BroadcastConfigSync(ctx)
}

func extractBackupTarGz(archivePath, destDir string, allowEncryptedPayload bool) (*backupManifest, error) {
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("not a valid gzip archive: %w", err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	var totalWritten int64
	var manifest *backupManifest

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("corrupted tar archive: %w", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			return nil, fmt.Errorf("unsupported tar entry type for %q", hdr.Name)
		}

		cleanName, ok := sanitizeBackupTarPath(hdr.Name, allowEncryptedPayload)
		if !ok {
			return nil, fmt.Errorf("unexpected or unsafe file in backup: %q", hdr.Name)
		}

		if cleanName == "manifest.json" {
			if hdr.Size > maxBackupManifestBytes {
				return nil, errors.New("manifest.json is too large")
			}
			b, rErr := io.ReadAll(io.LimitReader(tr, maxBackupManifestBytes+1))
			if rErr != nil {
				return nil, fmt.Errorf("read manifest.json: %w", rErr)
			}
			var m backupManifest
			if jErr := json.Unmarshal(b, &m); jErr != nil {
				return nil, fmt.Errorf("invalid manifest.json: %w", jErr)
			}
			if m.Format != backupFormatV1 {
				return nil, fmt.Errorf("unsupported backup format %q", m.Format)
			}
			manifest = &m
			continue
		}

		targetPath := filepath.Join(destDir, filepath.FromSlash(cleanName))
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
			return nil, err
		}
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, err
		}
		remaining := maxBackupExtractBytes - totalWritten
		if remaining <= 0 {
			_ = out.Close()
			return nil, errors.New("backup archive exceeds maximum extracted size")
		}
		n, copyErr := io.Copy(out, io.LimitReader(tr, remaining+1))
		closeErr := out.Close()
		if copyErr != nil {
			return nil, fmt.Errorf("extract %s: %w", cleanName, copyErr)
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if n > remaining {
			return nil, errors.New("backup archive exceeds maximum extracted size")
		}
		totalWritten += n
	}

	if manifest == nil {
		return nil, errors.New("backup archive is missing manifest.json")
	}
	return manifest, nil
}

// sanitizeBackupTarPath allows only the strict whitelist of files that belong in a Nex backup.
func sanitizeBackupTarPath(raw string, allowEncryptedPayload bool) (string, bool) {
	trimmed := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "./")
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, "\\") {
		return "", false
	}
	parts := strings.Split(trimmed, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return "", false
		}
	}
	switch trimmed {
	case "manifest.json", "main.db", "archive.db", "vault.key":
		return trimmed, true
	case "payload.enc":
		return trimmed, allowEncryptedPayload
	}
	if strings.HasPrefix(trimmed, "blobs/") && strings.HasSuffix(trimmed, ".zst") && len(parts) <= 4 {
		return trimmed, true
	}
	return "", false
}
