package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestComputeStorageUsageAndSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Seed preferences, credentials, provider, sessions across 2 workspaces, blobs, memories, and archived session.
	prefs := DefaultUserPreferences()
	prefs.Theme = "light"
	prefs.GlobalInstructions = "always test backup"
	if err := st.SaveUserPreferences(ctx, prefs); err != nil {
		t.Fatalf("SaveUserPreferences: %v", err)
	}
	credCreated, err := st.UpsertCredential(ctx, CredentialRecord{
		Name:        "backup_cred",
		StorageMode: "server_synced",
		Scope:       "global",
		Enabled:     true,
		Entries:     []CredentialEntry{{Key: "API_SECRET", Value: "super-secret-value-42"}},
	})
	if err != nil {
		t.Fatalf("UpsertCredential: %v", err)
	}
	if _, err := st.SetLocalCredentialValue(ctx, credCreated.ID, "API_SECRET", "super-secret-value-42"); err != nil {
		t.Fatalf("SetLocalCredentialValue: %v", err)
	}

	blobHash, _, err := st.PutBlob(ctx, []byte("hello world blob payload repeated repeated repeated repeated"), "text/plain", 1)
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}

	now := time.Now().UnixMilli()
	if _, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:            "sess_ws_a",
		RunnerID:      "run_1",
		Title:         "Workspace A session",
		WorkspacePath: "/work/alpha",
		CreatedAt:     now,
		UpdatedAt:     now,
		LastActiveAt:  now,
	}); err != nil {
		t.Fatalf("CreateOrUpdateSession alpha: %v", err)
	}
	if _, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID:  "sess_ws_a",
		Seq:        1,
		EventType:  "message_end",
		Payload:    json.RawMessage(`{"role":"user","content":"alpha message payload"}`),
		BlobHashes: []string{blobHash},
		CreatedAt:  now,
	}, false); err != nil {
		t.Fatalf("AppendSessionEvent alpha: %v", err)
	}

	if _, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:            "sess_ws_b",
		RunnerID:      "run_1",
		Title:         "Workspace B archived",
		WorkspacePath: "/work/beta",
		CreatedAt:     now,
		UpdatedAt:     now,
		LastActiveAt:  now,
	}); err != nil {
		t.Fatalf("CreateOrUpdateSession beta: %v", err)
	}
	if _, err := st.AppendSessionEvent(ctx, SessionEvent{
		SessionID: "sess_ws_b",
		Seq:       1,
		EventType: "message_end",
		Payload:   json.RawMessage(`{"role":"user","content":"beta archived message payload"}`),
		CreatedAt: now,
	}, false); err != nil {
		t.Fatalf("AppendSessionEvent beta: %v", err)
	}
	if err := st.ArchiveSession(ctx, "sess_ws_b"); err != nil {
		t.Fatalf("ArchiveSession beta: %v", err)
	}

	if _, err := st.UpsertMemory(ctx, MemoryRecord{
		Scope:         "project",
		WorkspacePath: "/work/alpha",
		Category:      "fact",
		Title:         "Alpha fact",
		Content:       "Alpha uses Go 1.27",
	}); err != nil {
		t.Fatalf("UpsertMemory: %v", err)
	}

	usage, err := st.ComputeStorageUsage(ctx)
	if err != nil {
		t.Fatalf("ComputeStorageUsage: %v", err)
	}
	if usage.MainDBBytes <= 0 || usage.ArchiveDBBytes <= 0 || usage.BlobsBytes <= 0 || usage.TotalBytes <= 0 {
		t.Fatalf("expected positive disk usage, got %+v", usage)
	}
	if usage.ActiveSessionCount != 1 || usage.ArchiveSessionCount != 1 {
		t.Fatalf("unexpected session counts: active=%d archive=%d", usage.ActiveSessionCount, usage.ArchiveSessionCount)
	}
	if len(usage.Workspaces) != 2 {
		t.Fatalf("expected 2 workspaces, got %d: %+v", len(usage.Workspaces), usage.Workspaces)
	}

	wsByPath := map[string]WorkspaceStorageUsage{}
	for _, w := range usage.Workspaces {
		wsByPath[w.WorkspacePath] = w
	}
	alpha := wsByPath[NormalizeWorkspaceKey("/work/alpha")]
	if alpha.ActiveSessionCount != 1 || alpha.BlobCount != 1 || alpha.BlobBytes <= 0 || alpha.ActiveDataBytes <= 0 {
		t.Fatalf("unexpected alpha workspace usage: %+v", alpha)
	}
	beta := wsByPath[NormalizeWorkspaceKey("/work/beta")]
	if beta.ArchiveSessionCount != 1 || beta.ArchiveDataBytes <= 0 {
		t.Fatalf("unexpected beta workspace usage: %+v", beta)
	}

	// Snapshot to staging dir and copy vault.key + blobs like backup export does.
	snapDir := t.TempDir()
	if err := st.SnapshotTo(ctx, snapDir); err != nil {
		t.Fatalf("SnapshotTo: %v", err)
	}
	if err := copyFileAtomic(filepath.Join(dir, vaultKeyFileName), filepath.Join(snapDir, vaultKeyFileName), 0o600); err != nil {
		t.Fatalf("copy vault.key: %v", err)
	}
	if err := copyDirContents(filepath.Join(dir, "blobs"), filepath.Join(snapDir, "blobs")); err != nil {
		t.Fatalf("copy blobs: %v", err)
	}

	// Open a fresh target store with different data, then restore from snapshot.
	targetDir := t.TempDir()
	dst, err := Open(targetDir)
	if err != nil {
		t.Fatalf("Open target: %v", err)
	}
	defer dst.Close()

	if err := dst.RestoreFromSnapshot(ctx, snapDir); err != nil {
		t.Fatalf("RestoreFromSnapshot: %v", err)
	}

	gotPrefs, err := dst.GetUserPreferences(ctx)
	if err != nil || gotPrefs.Theme != "light" || gotPrefs.GlobalInstructions != "always test backup" {
		t.Fatalf("restored prefs mismatch: %+v err=%v", gotPrefs, err)
	}
	gotSess, err := dst.GetSession(ctx, "sess_ws_a")
	if err != nil || gotSess == nil || gotSess.Title != "Workspace A session" {
		t.Fatalf("restored active session mismatch: %+v err=%v", gotSess, err)
	}
	archived, err := dst.ListArchivedSessions(ctx, 10, 0)
	if err != nil || len(archived) != 1 || archived[0].ID != "sess_ws_b" {
		t.Fatalf("restored archived sessions mismatch: %+v err=%v", archived, err)
	}
	gotBlob, _, err := dst.GetBlob(ctx, blobHash)
	if err != nil || string(gotBlob) != "hello world blob payload repeated repeated repeated repeated" {
		t.Fatalf("restored blob mismatch: %q err=%v", string(gotBlob), err)
	}
	cred, err := dst.GetCredentialByName(ctx, "backup_cred")
	if err != nil || cred == nil {
		t.Fatalf("restored credential missing: %v", err)
	}
	vals, err := dst.ListLocalCredentialValues(ctx, cred.ID)
	if err != nil || vals["API_SECRET"] != "super-secret-value-42" {
		t.Fatalf("restored encrypted credential failed to decrypt: %v err=%v", vals, err)
	}

	// Corrupted main.db must be rejected without damaging the restored store.
	badDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(badDir, "main.db"), []byte("not a sqlite file"), 0o600)
	_ = os.WriteFile(filepath.Join(badDir, "archive.db"), []byte("not a sqlite file"), 0o600)
	if err := dst.RestoreFromSnapshot(ctx, badDir); err == nil {
		t.Fatalf("expected error restoring corrupted sqlite")
	}
	// Existing data must still be intact.
	if s2, err := dst.GetSession(ctx, "sess_ws_a"); err != nil || s2 == nil {
		t.Fatalf("store damaged after rejected restore: %+v err=%v", s2, err)
	}
}
