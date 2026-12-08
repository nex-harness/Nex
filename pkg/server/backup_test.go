package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/store"
)

func seedBackupTestStore(t *testing.T, st *store.Store) (blobHash string) {
	t.Helper()
	ctx := context.Background()
	prefs := store.DefaultUserPreferences()
	prefs.Theme = "light"
	prefs.GlobalInstructions = "backup-test-instructions"
	if err := st.SaveUserPreferences(ctx, prefs); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProvider(ctx, store.ProviderRecord{
		ID:      "prov_backup",
		Name:    "Backup Provider",
		Driver:  "openai_chat",
		BaseURL: "https://api.example.test/v1",
		APIKey:  "sk-backup-1234",
		Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	cred, err := st.UpsertCredential(ctx, store.CredentialRecord{
		Name:        "my_secret",
		StorageMode: "server_synced",
		Scope:       "global",
		Enabled:     true,
		Entries:     []store.CredentialEntry{{Key: "TOKEN", Value: "tok-val-999"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetLocalCredentialValue(ctx, cred.ID, "TOKEN", "tok-val-999"); err != nil {
		t.Fatal(err)
	}
	h, _, err := st.PutBlob(ctx, []byte("backup blob content 0123456789"), "text/plain", 1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, err := st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:            "sess_backup_1",
		RunnerID:      "run_a",
		Title:         "Alpha Chat",
		WorkspacePath: "/repo/alpha",
		CreatedAt:     now,
		UpdatedAt:     now,
		LastActiveAt:  now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendSessionEvent(ctx, store.SessionEvent{
		SessionID:  "sess_backup_1",
		Seq:        1,
		EventType:  "message_end",
		Payload:    json.RawMessage(`{"role":"user","content":"hello from alpha"}`),
		BlobHashes: []string{h},
		CreatedAt:  now,
	}, false); err != nil {
		t.Fatal(err)
	}
	return h
}

func exportBackupBytes(t *testing.T, baseURL, password string, includeBlobs bool) ([]byte, *http.Response) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"password":      password,
		"include_blobs": includeBlobs,
	})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/backup/export", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return data, res
}

func importBackupMultipart(t *testing.T, baseURL string, archive []byte, password string) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if password != "" {
		_ = mw.WriteField("password", password)
	}
	fw, err := mw.CreateFormFile("file", "backup.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(archive)
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/backup/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestStorageUsageAndPlainBackupRoundTrip(t *testing.T) {
	_, ts1, st1 := newTestServer(t, nil)
	blobHash := seedBackupTestStore(t, st1)

	// 1. Storage usage API returns overall + per-workspace breakdown.
	code, usageBody := doJSON(t, http.MethodGet, ts1.URL+"/api/v1/storage/usage", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage/usage status=%d body=%v", code, usageBody)
	}
	if total, _ := usageBody["total_bytes"].(float64); total <= 0 {
		t.Fatalf("expected total_bytes > 0, got %v", usageBody)
	}
	wsList, _ := usageBody["workspaces"].([]any)
	if len(wsList) != 1 {
		t.Fatalf("expected 1 workspace, got %v", wsList)
	}

	// 2. Export plain tar.gz and verify it is NOT double-gzipped and contains expected entries.
	archiveBytes, res := exportBackupBytes(t, ts1.URL, "", true)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("export status=%d", res.StatusCode)
	}
	if res.Header.Get("Content-Encoding") != "" {
		t.Fatalf("export should bypass gzip middleware, got Content-Encoding=%q", res.Header.Get("Content-Encoding"))
	}
	if res.Header.Get("X-Backup-Encrypted") != "false" {
		t.Fatalf("expected X-Backup-Encrypted=false, got %q", res.Header.Get("X-Backup-Encrypted"))
	}
	gr, err := gzip.NewReader(bytes.NewReader(archiveBytes))
	if err != nil {
		t.Fatalf("exported archive is not valid gzip: %v", err)
	}
	tr := tar.NewReader(gr)
	entries := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar read error: %v", err)
		}
		entries[hdr.Name] = true
	}
	_ = gr.Close()
	for _, want := range []string{"manifest.json", "main.db", "archive.db", "vault.key"} {
		if !entries[want] {
			t.Fatalf("missing %s in exported tar.gz; got %v", want, entries)
		}
	}

	// 3. Import into a fresh server and verify config, session, blob, and encrypted credential restored.
	_, ts2, st2 := newTestServer(t, nil)
	impCode, impBody := importBackupMultipart(t, ts2.URL, archiveBytes, "")
	if impCode != http.StatusOK || impBody["ok"] != true {
		t.Fatalf("import failed: status=%d body=%v", impCode, impBody)
	}
	ctx := context.Background()
	if prov, err := st2.GetProvider(ctx, "prov_backup"); err != nil || prov == nil || prov.APIKey != "sk-backup-1234" {
		t.Fatalf("provider not restored: %+v err=%v", prov, err)
	}
	if sess, err := st2.GetSession(ctx, "sess_backup_1"); err != nil || sess == nil || sess.Title != "Alpha Chat" {
		t.Fatalf("session not restored: %+v err=%v", sess, err)
	}
	if raw, _, err := st2.GetBlob(ctx, blobHash); err != nil || string(raw) != "backup blob content 0123456789" {
		t.Fatalf("blob not restored: %q err=%v", string(raw), err)
	}
	if cred, err := st2.GetCredentialByName(ctx, "my_secret"); err != nil || cred == nil {
		t.Fatalf("credential not restored: %v", err)
	} else if vals, err := st2.ListLocalCredentialValues(ctx, cred.ID); err != nil || vals["TOKEN"] != "tok-val-999" {
		t.Fatalf("credential secret mismatch after restore: %v err=%v", vals, err)
	}
}

func TestEncryptedBackupRoundTripAndErrors(t *testing.T) {
	_, ts1, st1 := newTestServer(t, nil)
	seedBackupTestStore(t, st1)

	const secretPwd = "My-Backup-Passphrase-2026!"
	archiveBytes, res := exportBackupBytes(t, ts1.URL, secretPwd, true)
	if res.StatusCode != http.StatusOK || res.Header.Get("X-Backup-Encrypted") != "true" {
		t.Fatalf("encrypted export failed: status=%d hdr=%q", res.StatusCode, res.Header.Get("X-Backup-Encrypted"))
	}

	// Verify outer tar.gz contains ONLY manifest.json (encrypted=true) and payload.enc (no plaintext DB/secrets).
	gr, err := gzip.NewReader(bytes.NewReader(archiveBytes))
	if err != nil {
		t.Fatalf("outer gzip invalid: %v", err)
	}
	tr := tar.NewReader(gr)
	entries := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		entries[hdr.Name] = true
	}
	_ = gr.Close()
	if !entries["manifest.json"] || !entries["payload.enc"] || entries["main.db"] || entries["vault.key"] {
		t.Fatalf("unexpected outer entries in encrypted tar.gz: %v", entries)
	}
	if bytes.Contains(archiveBytes, []byte("sk-backup-1234")) || bytes.Contains(archiveBytes, []byte("hello from alpha")) {
		t.Fatalf("encrypted backup leaked plaintext content")
	}

	_, ts2, st2 := newTestServer(t, nil)

	// Missing password -> backup_password_required
	code, body := importBackupMultipart(t, ts2.URL, archiveBytes, "")
	if code != http.StatusBadRequest || body["code"] != backupErrPasswordRequired {
		t.Fatalf("missing password: status=%d body=%v", code, body)
	}

	// Wrong password -> backup_wrong_password
	code, body = importBackupMultipart(t, ts2.URL, archiveBytes, "wrong-password")
	if code != http.StatusBadRequest || body["code"] != backupErrWrongPassword {
		t.Fatalf("wrong password: status=%d body=%v", code, body)
	}

	// Correct password -> succeeds
	code, body = importBackupMultipart(t, ts2.URL, archiveBytes, secretPwd)
	if code != http.StatusOK || body["ok"] != true || body["encrypted"] != true {
		t.Fatalf("correct password import failed: status=%d body=%v", code, body)
	}
	if sess, err := st2.GetSession(context.Background(), "sess_backup_1"); err != nil || sess == nil {
		t.Fatalf("session missing after encrypted restore: %+v err=%v", sess, err)
	}
}

func TestBackupImportRejectsPathTraversal(t *testing.T) {
	_, ts, _ := newTestServer(t, nil)

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	_ = tarAddBytes(tw, "manifest.json", []byte(`{"format":"nex.backup.v1","encrypted":false}`), 0o600)
	_ = tarAddBytes(tw, "../evil.txt", []byte("pwn"), 0o600)
	_ = tw.Close()
	_ = gw.Close()

	code, body := importBackupMultipart(t, ts.URL, buf.Bytes(), "")
	if code != http.StatusBadRequest || body["code"] != backupErrInvalidArchive {
		t.Fatalf("path traversal should be rejected: status=%d body=%v", code, body)
	}
	if errMsg, _ := body["error"].(string); !strings.Contains(errMsg, "unsafe") {
		t.Fatalf("unexpected error message: %q", errMsg)
	}
}

func TestBackupExportRequiresAuthWhenEnabled(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv, err := New(Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	code, body := doJSON(t, http.MethodPut, ts.URL+"/api/v1/auth/password", "", map[string]any{"new_password": "test-auth-password"})
	if code != http.StatusOK {
		t.Fatalf("set password: %d %v", code, body)
	}
	if code, _ := doJSON(t, http.MethodGet, ts.URL+"/api/v1/storage/usage", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("storage usage without auth = %d, want 401", code)
	}
	if code, _ := doJSON(t, http.MethodPost, ts.URL+"/api/v1/storage/optimize", "", map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("storage optimize without auth = %d, want 401", code)
	}
	if _, res := exportBackupBytes(t, ts.URL, "", true); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("backup export without auth = %d, want 401", res.StatusCode)
	}
}

func TestStorageOptimizeEndpoint(t *testing.T) {
	_, ts, st := newTestServer(t, nil)
	seedBackupTestStore(t, st)
	// Add an orphan blob so optimize has something concrete to reclaim.
	if _, _, err := st.PutBlob(context.Background(), []byte(strings.Repeat("ORPHAN", 2048)), "application/octet-stream", 1); err != nil {
		t.Fatal(err)
	}
	code, body := doJSON(t, http.MethodPost, ts.URL+"/api/v1/storage/optimize", "", map[string]any{
		"include_runners": false,
	})
	if code != http.StatusOK {
		t.Fatalf("POST /api/v1/storage/optimize status=%d body=%v", code, body)
	}
	srvRes, _ := body["server"].(map[string]any)
	if srvRes == nil {
		t.Fatalf("missing server result in response: %v", body)
	}
	if orphans, _ := srvRes["orphan_blobs_deleted"].(float64); orphans < 1 {
		t.Fatalf("expected >=1 orphan blob deleted, got %v", srvRes)
	}
	if body["usage"] == nil {
		t.Fatalf("expected refreshed usage summary in response: %v", body)
	}
}
