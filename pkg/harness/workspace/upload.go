package workspace

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// maxUploadChunkBytes caps the decoded size of a single fs_upload chunk. The Server WS
	// read limit is 16 MiB (base64 inflates by ~4/3), so 8 MiB per chunk stays well clear.
	maxUploadChunkBytes = 8 << 20
	// maxUploadFileBytes caps the total size of one uploaded file.
	maxUploadFileBytes = 512 << 20
	// uploadStaleAfter drops abandoned multi-chunk uploads and removes their partial files.
	uploadStaleAfter = 10 * time.Minute
)

// uploadState tracks an in-flight multi-chunk upload so chunks can be appended in order.
type uploadState struct {
	absPath string
	relPath string
	written int64
	touched time.Time
}

// UploadResult is returned for every fs_upload request.
type UploadResult struct {
	UploadID string `json:"upload_id"`
	RelPath  string `json:"rel_path,omitempty"`
	AbsPath  string `json:"abs_path,omitempty"`
	Name     string `json:"name,omitempty"`
	Size     int64  `json:"size"`
	Done     bool   `json:"done"`
}

// sanitizeUploadName strips any directory component so uploads can only land in the workspace root.
func sanitizeUploadName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("file_name is required")
	}
	// Drop any path separators (both slash styles) so "a/b/../../evil" collapses to "evil".
	name = strings.ReplaceAll(name, "\\", "/")
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("invalid file name %q", raw)
	}
	if len(name) > 255 {
		name = name[:255]
	}
	return name, nil
}

// uniqueUploadPath resolves a non-existing destination for name inside absRoot, appending
// -1/-2/... before the extension on collisions.
func uniqueUploadPath(absRoot, name string) (absPath string, relPath string, err error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 0; i < 1000; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		abs := filepath.Join(absRoot, candidate)
		if _, statErr := os.Lstat(abs); statErr == nil {
			continue
		} else if !os.IsNotExist(statErr) {
			return "", "", statErr
		}
		return abs, candidate, nil
	}
	return "", "", fmt.Errorf("cannot find a free file name for %q", name)
}

func randomUploadID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("up_%d", time.Now().UnixNano())
	}
	return "up_" + hex.EncodeToString(buf)
}

// pruneStaleUploadsLocked removes abandoned uploads and their partial files.
// Caller must hold s.mu.
func (s *Service) pruneStaleUploadsLocked() {
	now := time.Now()
	for id, st := range s.uploads {
		if now.Sub(st.touched) > uploadStaleAfter {
			_ = os.Remove(st.absPath)
			delete(s.uploads, id)
		}
	}
}

// abortUploadLocked deletes a partial file and forgets the upload. Caller must hold s.mu.
func (s *Service) abortUploadLocked(id string) {
	if st, ok := s.uploads[id]; ok {
		_ = os.Remove(st.absPath)
		delete(s.uploads, id)
	}
}

// UploadFile appends one base64 chunk of a file into the workspace root. The first chunk
// (Offset == 0) allocates a de-duplicated file name and returns an upload id; subsequent
// chunks must reuse that id with monotonically increasing offsets.
func (s *Service) UploadFile(_ context.Context, rootDir string, req Request) (*UploadResult, error) {
	absRoot, _, err := safeJoinWorkspace(rootDir, "")
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.DataB64))
	if err != nil {
		return nil, fmt.Errorf("invalid base64 payload: %w", err)
	}
	if len(data) > maxUploadChunkBytes {
		return nil, fmt.Errorf("chunk too large: %d > %d bytes", len(data), maxUploadChunkBytes)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uploads == nil {
		s.uploads = map[string]*uploadState{}
	}
	s.pruneStaleUploadsLocked()

	var st *uploadState
	uploadID := strings.TrimSpace(req.UploadID)
	if req.Offset == 0 {
		name, nameErr := sanitizeUploadName(req.FileName)
		if nameErr != nil {
			return nil, nameErr
		}
		absPath, relPath, pathErr := uniqueUploadPath(absRoot, name)
		if pathErr != nil {
			return nil, pathErr
		}
		f, createErr := os.OpenFile(absPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if createErr != nil {
			return nil, createErr
		}
		_ = f.Close()

		if uploadID == "" {
			uploadID = randomUploadID()
		}
		st = &uploadState{absPath: absPath, relPath: relPath, touched: time.Now()}
		s.uploads[uploadID] = st
	} else {
		if uploadID == "" {
			return nil, errors.New("upload_id is required for non-initial chunks")
		}
		found, ok := s.uploads[uploadID]
		if !ok {
			return nil, fmt.Errorf("unknown or expired upload %q", uploadID)
		}
		if req.Offset != found.written {
			return nil, fmt.Errorf("out-of-order chunk: offset %d, expected %d", req.Offset, found.written)
		}
		st = found
	}

	if st.written+int64(len(data)) > maxUploadFileBytes {
		s.abortUploadLocked(uploadID)
		return nil, fmt.Errorf("file exceeds the %d MiB upload limit", maxUploadFileBytes>>20)
	}

	f, openErr := os.OpenFile(st.absPath, os.O_WRONLY, 0o644)
	if openErr != nil {
		s.abortUploadLocked(uploadID)
		return nil, openErr
	}
	if _, seekErr := f.Seek(st.written, 0); seekErr != nil {
		_ = f.Close()
		s.abortUploadLocked(uploadID)
		return nil, seekErr
	}
	if len(data) > 0 {
		if _, writeErr := f.Write(data); writeErr != nil {
			_ = f.Close()
			s.abortUploadLocked(uploadID)
			return nil, writeErr
		}
	}
	if closeErr := f.Close(); closeErr != nil {
		s.abortUploadLocked(uploadID)
		return nil, closeErr
	}
	st.written += int64(len(data))
	st.touched = time.Now()

	result := &UploadResult{
		UploadID: uploadID,
		RelPath:  st.relPath,
		AbsPath:  st.absPath,
		Name:     filepath.Base(st.relPath),
		Size:     st.written,
	}
	if req.Final {
		delete(s.uploads, uploadID)
		result.Done = true
	}
	return result, nil
}
