package workspace

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func uploadReq(t *testing.T, svc *Service, dir string, payload map[string]any) (*UploadResult, error) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	out, callErr := svc.HandleRequest(context.Background(), dir, raw)
	if callErr != nil {
		return nil, callErr
	}
	var res UploadResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode upload result: %v (%s)", err, string(out))
	}
	return &res, nil
}

func TestUploadFileSingleAndMultiChunk(t *testing.T) {
	dir := t.TempDir()
	svc := NewService()

	// Single-chunk upload (typical small file paste)
	content := []byte("hello nex upload\n")
	res, err := uploadReq(t, svc, dir, map[string]any{
		"action":    "fs_upload",
		"file_name": "notes.txt",
		"offset":    0,
		"final":     true,
		"data_b64":  base64.StdEncoding.EncodeToString(content),
	})
	if err != nil {
		t.Fatalf("single chunk upload failed: %v", err)
	}
	if !res.Done || res.RelPath != "notes.txt" || res.Size != int64(len(content)) {
		t.Fatalf("unexpected single-chunk result: %+v", res)
	}
	wantAbs, _ := filepath.EvalSymlinks(filepath.Join(dir, "notes.txt"))
	gotAbs, _ := filepath.EvalSymlinks(res.AbsPath)
	if res.AbsPath == "" || (wantAbs != "" && gotAbs != wantAbs) {
		t.Fatalf("unexpected abs_path: got %q want %q", res.AbsPath, filepath.Join(dir, "notes.txt"))
	}
	got, err := os.ReadFile(filepath.Join(dir, "notes.txt"))
	if err != nil || string(got) != string(content) {
		t.Fatalf("file content mismatch: %q err=%v", string(got), err)
	}

	// Multi-chunk upload: two chunks appended in order
	part1, part2 := []byte("first-half-"), []byte("second-half")
	first, err := uploadReq(t, svc, dir, map[string]any{
		"action":    "fs_upload",
		"file_name": "big.bin",
		"offset":    0,
		"data_b64":  base64.StdEncoding.EncodeToString(part1),
	})
	if err != nil {
		t.Fatalf("chunk 1 failed: %v", err)
	}
	if first.Done || first.UploadID == "" || first.Size != int64(len(part1)) {
		t.Fatalf("unexpected chunk 1 result: %+v", first)
	}
	second, err := uploadReq(t, svc, dir, map[string]any{
		"action":    "fs_upload",
		"upload_id": first.UploadID,
		"offset":    len(part1),
		"final":     true,
		"data_b64":  base64.StdEncoding.EncodeToString(part2),
	})
	if err != nil {
		t.Fatalf("chunk 2 failed: %v", err)
	}
	if !second.Done || second.RelPath != "big.bin" || second.Size != int64(len(part1)+len(part2)) {
		t.Fatalf("unexpected chunk 2 result: %+v", second)
	}
	got, err = os.ReadFile(filepath.Join(dir, "big.bin"))
	if err != nil || string(got) != "first-half-second-half" {
		t.Fatalf("multi-chunk content mismatch: %q err=%v", string(got), err)
	}

	// Empty file upload still creates the file
	empty, err := uploadReq(t, svc, dir, map[string]any{
		"action":    "fs_upload",
		"file_name": "empty.txt",
		"offset":    0,
		"final":     true,
		"data_b64":  "",
	})
	if err != nil || !empty.Done || empty.Size != 0 {
		t.Fatalf("empty upload failed: %+v err=%v", empty, err)
	}
	if info, statErr := os.Stat(filepath.Join(dir, "empty.txt")); statErr != nil || info.Size() != 0 {
		t.Fatalf("empty file missing: %v", statErr)
	}
}

func TestUploadFileDeduplicatesNames(t *testing.T) {
	dir := t.TempDir()
	svc := NewService()
	_ = os.WriteFile(filepath.Join(dir, "report.pdf"), []byte("existing"), 0o644)

	upload := func(name string) string {
		t.Helper()
		res, err := uploadReq(t, svc, dir, map[string]any{
			"action":    "fs_upload",
			"file_name": name,
			"offset":    0,
			"final":     true,
			"data_b64":  base64.StdEncoding.EncodeToString([]byte("new")),
		})
		if err != nil {
			t.Fatalf("upload %q failed: %v", name, err)
		}
		return res.RelPath
	}

	if rel := upload("report.pdf"); rel != "report-1.pdf" {
		t.Fatalf("expected report-1.pdf, got %q", rel)
	}
	if rel := upload("report.pdf"); rel != "report-2.pdf" {
		t.Fatalf("expected report-2.pdf, got %q", rel)
	}
	if rel := upload("noext"); rel != "noext" {
		t.Fatalf("expected noext, got %q", rel)
	}
	if rel := upload("noext"); rel != "noext-1" {
		t.Fatalf("expected noext-1, got %q", rel)
	}
	// Original file untouched
	if data, _ := os.ReadFile(filepath.Join(dir, "report.pdf")); string(data) != "existing" {
		t.Fatalf("existing file was overwritten: %q", string(data))
	}
}

func TestUploadFileRejectsTraversalAndBadChunks(t *testing.T) {
	dir := t.TempDir()
	svc := NewService()

	// Directory components must be stripped: uploads only land in the workspace root.
	res, err := uploadReq(t, svc, dir, map[string]any{
		"action":    "fs_upload",
		"file_name": "../../etc/evil.txt",
		"offset":    0,
		"final":     true,
		"data_b64":  base64.StdEncoding.EncodeToString([]byte("x")),
	})
	if err != nil {
		t.Fatalf("traversal upload should sanitize, not fail: %v", err)
	}
	if res.RelPath != "evil.txt" {
		t.Fatalf("expected sanitized rel path evil.txt, got %q", res.RelPath)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(dir), "evil.txt")); statErr == nil {
		t.Fatalf("upload escaped the workspace root!")
	}

	// Empty / dot-only names are rejected.
	for _, bad := range []string{"", "   ", "..", "a/b/"} {
		if _, err := uploadReq(t, svc, dir, map[string]any{
			"action":    "fs_upload",
			"file_name": bad,
			"data_b64":  "",
		}); err == nil {
			t.Fatalf("expected rejection for file_name %q", bad)
		}
	}

	// Invalid base64 is rejected.
	if _, err := uploadReq(t, svc, dir, map[string]any{
		"action":    "fs_upload",
		"file_name": "bad.bin",
		"data_b64":  "!!!not-base64!!!",
	}); err == nil {
		t.Fatalf("expected invalid base64 rejection")
	}

	// Non-initial chunk without upload_id and out-of-order offsets are rejected.
	if _, err := uploadReq(t, svc, dir, map[string]any{
		"action":   "fs_upload",
		"offset":   5,
		"data_b64": base64.StdEncoding.EncodeToString([]byte("x")),
	}); err == nil {
		t.Fatalf("expected missing upload_id rejection")
	}
	first, err := uploadReq(t, svc, dir, map[string]any{
		"action":    "fs_upload",
		"file_name": "seq.bin",
		"data_b64":  base64.StdEncoding.EncodeToString([]byte("abc")),
	})
	if err != nil {
		t.Fatalf("initial chunk failed: %v", err)
	}
	if _, err := uploadReq(t, svc, dir, map[string]any{
		"action":    "fs_upload",
		"upload_id": first.UploadID,
		"offset":    99,
		"final":     true,
		"data_b64":  base64.StdEncoding.EncodeToString([]byte("x")),
	}); err == nil || !strings.Contains(err.Error(), "out-of-order") {
		t.Fatalf("expected out-of-order rejection, got %v", err)
	}
	// Unknown upload id
	if _, err := uploadReq(t, svc, dir, map[string]any{
		"action":    "fs_upload",
		"upload_id": "up_missing",
		"offset":    3,
		"data_b64":  base64.StdEncoding.EncodeToString([]byte("x")),
	}); err == nil {
		t.Fatalf("expected unknown upload rejection")
	}
}

func TestUploadFileEnforcesSizeLimits(t *testing.T) {
	dir := t.TempDir()
	svc := NewService()

	// A chunk larger than maxUploadChunkBytes is rejected.
	tooBig := make([]byte, maxUploadChunkBytes+1)
	if _, err := svc.UploadFile(context.Background(), dir, Request{
		Action:   "fs_upload",
		FileName: "huge.bin",
		DataB64:  base64.StdEncoding.EncodeToString(tooBig),
	}); err == nil {
		t.Fatalf("expected oversized chunk rejection")
	}

	// Total size overflow aborts the upload and removes the partial file.
	svc.mu.Lock()
	svc.uploads["up_test"] = &uploadState{
		absPath: filepath.Join(dir, "partial.bin"),
		relPath: "partial.bin",
		written: maxUploadFileBytes,
		touched: time.Now(),
	}
	svc.mu.Unlock()
	_ = os.WriteFile(filepath.Join(dir, "partial.bin"), []byte("x"), 0o644)
	if _, err := svc.UploadFile(context.Background(), dir, Request{
		Action:   "fs_upload",
		UploadID: "up_test",
		Offset:   maxUploadFileBytes,
		Final:    true,
		DataB64:  base64.StdEncoding.EncodeToString([]byte("more")),
	}); err == nil {
		t.Fatalf("expected total size limit rejection")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "partial.bin")); !os.IsNotExist(statErr) {
		t.Fatalf("aborted upload should clean up its partial file, stat err=%v", statErr)
	}
}
