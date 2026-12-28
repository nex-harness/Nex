package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// StorageUsageSummary reports overall disk usage of the Nex dataDir and a per-workspace breakdown.
type StorageUsageSummary struct {
	DataDir             string                  `json:"data_dir"`
	TotalBytes          int64                   `json:"total_bytes"`
	MainDBBytes         int64                   `json:"main_db_bytes"`
	ArchiveDBBytes      int64                   `json:"archive_db_bytes"`
	BlobsBytes          int64                   `json:"blobs_bytes"`
	BlobsCount          int                     `json:"blobs_count"`
	OtherBytes          int64                   `json:"other_bytes"`
	ActiveSessionCount  int                     `json:"active_session_count"`
	ArchiveSessionCount int                     `json:"archive_session_count"`
	Workspaces          []WorkspaceStorageUsage `json:"workspaces"`
}

// WorkspaceStorageUsage summarizes estimated storage consumed by a single workspace.
// Note: SQLite bytes are measured from row payload lengths (events + telemetry + memories)
// and blob bytes are summed from on-disk .zst files referenced by sessions in that workspace
// (shared deduplicated blobs may be counted in each referencing workspace).
type WorkspaceStorageUsage struct {
	WorkspacePath       string `json:"workspace_path"`
	ActiveSessionCount  int    `json:"active_session_count"`
	ArchiveSessionCount int    `json:"archive_session_count"`
	EventCount          int    `json:"event_count"`
	ActiveDataBytes     int64  `json:"active_data_bytes"`
	ArchiveDataBytes    int64  `json:"archive_data_bytes"`
	BlobBytes           int64  `json:"blob_bytes"`
	BlobCount           int    `json:"blob_count"`
	TotalBytes          int64  `json:"total_bytes"`
	LastActiveAt        int64  `json:"last_active_at"`
}

func fileSizeOrZero(path string) int64 {
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
		return fi.Size()
	}
	return 0
}

func sqliteBundleSize(dbPath string) int64 {
	return fileSizeOrZero(dbPath) + fileSizeOrZero(dbPath+"-wal") + fileSizeOrZero(dbPath+"-shm")
}

// ComputeStorageUsage inspects dataDir on disk and aggregates per-workspace storage usage
// across main.db, archive.db, and content-addressable blobs.
func (s *Store) ComputeStorageUsage(ctx context.Context) (*StorageUsageSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	summary := &StorageUsageSummary{
		DataDir:        s.dataDir,
		MainDBBytes:    sqliteBundleSize(s.mainPath),
		ArchiveDBBytes: sqliteBundleSize(s.archivePath),
		Workspaces:     []WorkspaceStorageUsage{},
	}

	// Scan blobs/ directory once to build hash -> on-disk compressed file size map.
	blobDiskSizes := make(map[string]int64)
	_ = filepath.WalkDir(s.blobsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil {
			return nil
		}
		sz := info.Size()
		summary.BlobsBytes += sz
		summary.BlobsCount++
		name := d.Name()
		if strings.HasSuffix(name, ".zst") {
			blobDiskSizes[strings.TrimSuffix(name, ".zst")] = sz
		}
		return nil
	})

	// Compute total bytes across all files in dataDir, so OtherBytes captures vault.key,
	// remote_identity.json, runner-binaries, models cache, tsnet sidecar, etc.
	var dirTotal int64
	_ = filepath.WalkDir(s.dataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			dirTotal += info.Size()
		}
		return nil
	})
	known := summary.MainDBBytes + summary.ArchiveDBBytes + summary.BlobsBytes
	if dirTotal > known {
		summary.OtherBytes = dirTotal - known
		summary.TotalBytes = dirTotal
	} else {
		summary.TotalBytes = known
	}

	type wsAcc struct {
		usage      WorkspaceStorageUsage
		blobHashes map[string]struct{}
	}
	wsMap := make(map[string]*wsAcc)
	getWS := func(rawPath string) *wsAcc {
		key := NormalizeWorkspaceKey(rawPath)
		acc, ok := wsMap[key]
		if !ok {
			acc = &wsAcc{
				usage:      WorkspaceStorageUsage{WorkspacePath: key},
				blobHashes: make(map[string]struct{}),
			}
			wsMap[key] = acc
		}
		return acc
	}

	// Map session_id -> workspace_path for both hot and cold sessions.
	activeSessWS := make(map[string]string)
	if rows, err := s.mainDB.QueryContext(ctx, `SELECT id, workspace_path, last_active_at FROM sessions`); err == nil {
		for rows.Next() {
			var id, wp string
			var lastActive int64
			if rows.Scan(&id, &wp, &lastActive) == nil {
				key := NormalizeWorkspaceKey(wp)
				activeSessWS[id] = key
				acc := getWS(key)
				acc.usage.ActiveSessionCount++
				if lastActive > acc.usage.LastActiveAt {
					acc.usage.LastActiveAt = lastActive
				}
				summary.ActiveSessionCount++
			}
		}
		rows.Close()
	}

	archiveSessWS := make(map[string]string)
	if rows, err := s.archiveDB.QueryContext(ctx, `SELECT id, workspace_path, last_active_at FROM sessions`); err == nil {
		for rows.Next() {
			var id, wp string
			var lastActive int64
			if rows.Scan(&id, &wp, &lastActive) == nil {
				key := NormalizeWorkspaceKey(wp)
				archiveSessWS[id] = key
				acc := getWS(key)
				acc.usage.ArchiveSessionCount++
				if lastActive > acc.usage.LastActiveAt {
					acc.usage.LastActiveAt = lastActive
				}
				summary.ArchiveSessionCount++
			}
		}
		rows.Close()
	}

	collectDBData := func(db *sql.DB, sessWS map[string]string, archived bool) {
		if rows, err := db.QueryContext(ctx, `
			SELECT session_id, COUNT(*), COALESCE(SUM(LENGTH(CAST(payload_json AS BLOB)) + LENGTH(CAST(blob_hashes_json AS BLOB))), 0)
			FROM session_events GROUP BY session_id
		`); err == nil {
			for rows.Next() {
				var sid string
				var cnt int
				var bytes int64
				if rows.Scan(&sid, &cnt, &bytes) == nil {
					acc := getWS(sessWS[sid])
					acc.usage.EventCount += cnt
					if archived {
						acc.usage.ArchiveDataBytes += bytes
					} else {
						acc.usage.ActiveDataBytes += bytes
					}
				}
			}
			rows.Close()
		}

		if rows, err := db.QueryContext(ctx, `
			SELECT session_id, blob_hashes_json FROM session_events
			WHERE blob_hashes_json != '' AND blob_hashes_json != '[]'
		`); err == nil {
			for rows.Next() {
				var sid, raw string
				if rows.Scan(&sid, &raw) == nil {
					var hs []string
					if json.Unmarshal([]byte(raw), &hs) == nil {
						acc := getWS(sessWS[sid])
						for _, h := range hs {
							if h != "" {
								acc.blobHashes[h] = struct{}{}
							}
						}
					}
				}
			}
			rows.Close()
		}

		if rows, err := db.QueryContext(ctx, `
			SELECT session_id, LENGTH(CAST(breakdown_json AS BLOB)), breakdown_json, system_prompt_blob_hash, raw_trace_blob_hash
			FROM turn_telemetry
		`); err == nil {
			for rows.Next() {
				var sid, bd, sysH, rawH string
				var bdBytes int64
				if rows.Scan(&sid, &bdBytes, &bd, &sysH, &rawH) == nil {
					acc := getWS(sessWS[sid])
					if archived {
						acc.usage.ArchiveDataBytes += bdBytes
					} else {
						acc.usage.ActiveDataBytes += bdBytes
					}
					if sysH != "" {
						acc.blobHashes[sysH] = struct{}{}
					}
					if rawH != "" {
						acc.blobHashes[rawH] = struct{}{}
					}
					if bd != "" && bd != "[]" {
						var items []ContextCategoryItem
						if json.Unmarshal([]byte(bd), &items) == nil {
							for _, it := range items {
								if it.BlobHash != "" {
									acc.blobHashes[it.BlobHash] = struct{}{}
								}
							}
						}
					}
				}
			}
			rows.Close()
		}
	}

	collectDBData(s.mainDB, activeSessWS, false)
	collectDBData(s.archiveDB, archiveSessWS, true)

	// File checkpoints (hot DB only) also reference blobs.
	if rows, err := s.mainDB.QueryContext(ctx, `SELECT session_id, blob_hash FROM file_checkpoints WHERE blob_hash != ''`); err == nil {
		for rows.Next() {
			var sid, h string
			if rows.Scan(&sid, &h) == nil {
				ws := activeSessWS[sid]
				if ws == "" {
					ws = archiveSessWS[sid]
				}
				acc := getWS(ws)
				acc.blobHashes[h] = struct{}{}
			}
		}
		rows.Close()
	}

	// Memories scoped to a workspace contribute directly to that workspace's active data bytes.
	if rows, err := s.mainDB.QueryContext(ctx, `
		SELECT workspace_path, COALESCE(SUM(LENGTH(CAST(title AS BLOB)) + LENGTH(CAST(content AS BLOB))), 0)
		FROM memories WHERE workspace_path != '' GROUP BY workspace_path
	`); err == nil {
		for rows.Next() {
			var wp string
			var bytes int64
			if rows.Scan(&wp, &bytes) == nil {
				acc := getWS(wp)
				acc.usage.ActiveDataBytes += bytes
			}
		}
		rows.Close()
	}

	for _, acc := range wsMap {
		for h := range acc.blobHashes {
			if sz, ok := blobDiskSizes[h]; ok {
				acc.usage.BlobBytes += sz
				acc.usage.BlobCount++
			}
		}
		acc.usage.TotalBytes = acc.usage.ActiveDataBytes + acc.usage.ArchiveDataBytes + acc.usage.BlobBytes
		summary.Workspaces = append(summary.Workspaces, acc.usage)
	}

	sort.Slice(summary.Workspaces, func(i, j int) bool {
		if summary.Workspaces[i].TotalBytes != summary.Workspaces[j].TotalBytes {
			return summary.Workspaces[i].TotalBytes > summary.Workspaces[j].TotalBytes
		}
		return summary.Workspaces[i].WorkspacePath < summary.Workspaces[j].WorkspacePath
	})

	return summary, nil
}

// SnapshotTo creates a consistent point-in-time snapshot of main.db and archive.db inside destDir
// using SQLite VACUUM INTO (safe with WAL mode while the server is running).
func (s *Store) SnapshotTo(ctx context.Context, destDir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return fmt.Errorf("store: mkdir snapshot dir: %w", err)
	}
	mainDst := filepath.Join(destDir, "main.db")
	archDst := filepath.Join(destDir, "archive.db")
	_ = os.Remove(mainDst)
	_ = os.Remove(archDst)

	if _, err := s.mainDB.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escapeSQLString(filepath.ToSlash(mainDst)))); err != nil {
		return fmt.Errorf("store: snapshot main.db: %w", err)
	}
	if _, err := s.archiveDB.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escapeSQLString(filepath.ToSlash(archDst)))); err != nil {
		return fmt.Errorf("store: snapshot archive.db: %w", err)
	}
	return nil
}

// RestoreFromSnapshot atomically swaps main.db, archive.db, vault.key, and blobs/ from stagedDir
// into the live Store, reopening SQLite handles and running idempotent schema migrations.
// If reopening fails, the previous files are rolled back so the running server stays healthy.
func (s *Store) RestoreFromSnapshot(ctx context.Context, stagedDir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	stagedMain := filepath.Join(stagedDir, "main.db")
	stagedArch := filepath.Join(stagedDir, "archive.db")
	if _, err := os.Stat(stagedMain); err != nil {
		return fmt.Errorf("store: backup missing main.db: %w", err)
	}
	if _, err := os.Stat(stagedArch); err != nil {
		return fmt.Errorf("store: backup missing archive.db: %w", err)
	}

	// Validate staged SQLite databases before touching live files.
	if err := validateSQLiteFile(ctx, stagedMain, []string{"sessions", "kv_settings", "providers"}); err != nil {
		return fmt.Errorf("store: invalid main.db in backup: %w", err)
	}
	if err := validateSQLiteFile(ctx, stagedArch, []string{"sessions", "session_events"}); err != nil {
		return fmt.Errorf("store: invalid archive.db in backup: %w", err)
	}

	// Checkpoint & close current SQLite connections cleanly.
	s.closeMainReadDB()
	_, _ = s.mainDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	_, _ = s.archiveDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	_ = s.mainDB.Close()
	_ = s.archiveDB.Close()

	// Preserve current live files in a sibling rollback dir inside dataDir so renames are atomic on the same filesystem.
	rollbackDir, err := os.MkdirTemp(s.dataDir, ".restore-rollback-*")
	if err != nil {
		// Try to reopen original DBs before returning.
		_ = s.reopenLocked()
		return fmt.Errorf("store: create rollback dir: %w", err)
	}
	defer os.RemoveAll(rollbackDir)

	moveIfExists := func(src, dst string) error {
		if _, statErr := os.Stat(src); errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		return os.Rename(src, dst)
	}

	// Move current files out of the way.
	liveVault := filepath.Join(s.dataDir, vaultKeyFileName)
	stagedVault := filepath.Join(stagedDir, vaultKeyFileName)
	hasStagedVault := false
	if _, err := os.Stat(stagedVault); err == nil {
		hasStagedVault = true
	}
	stagedBlobs := filepath.Join(stagedDir, "blobs")
	hasStagedBlobs := false
	if fi, err := os.Stat(stagedBlobs); err == nil && fi.IsDir() {
		hasStagedBlobs = true
	}

	// Remove stale WAL/SHM files for live DBs (already checkpointed + closed).
	for _, suf := range []string{"-wal", "-shm"} {
		_ = os.Remove(s.mainPath + suf)
		_ = os.Remove(s.archivePath + suf)
	}

	if err := moveIfExists(s.mainPath, filepath.Join(rollbackDir, "main.db")); err != nil {
		_ = s.reopenLocked()
		return err
	}
	if err := moveIfExists(s.archivePath, filepath.Join(rollbackDir, "archive.db")); err != nil {
		_ = moveIfExists(filepath.Join(rollbackDir, "main.db"), s.mainPath)
		_ = s.reopenLocked()
		return err
	}
	if hasStagedVault {
		_ = moveIfExists(liveVault, filepath.Join(rollbackDir, vaultKeyFileName))
	}
	if hasStagedBlobs {
		_ = moveIfExists(s.blobsDir, filepath.Join(rollbackDir, "blobs"))
	}

	rollback := func() {
		_ = os.Remove(s.mainPath)
		_ = os.Remove(s.archivePath)
		for _, suf := range []string{"-wal", "-shm"} {
			_ = os.Remove(s.mainPath + suf)
			_ = os.Remove(s.archivePath + suf)
		}
		_ = moveIfExists(filepath.Join(rollbackDir, "main.db"), s.mainPath)
		_ = moveIfExists(filepath.Join(rollbackDir, "archive.db"), s.archivePath)
		if hasStagedVault {
			_ = os.Remove(liveVault)
			_ = moveIfExists(filepath.Join(rollbackDir, vaultKeyFileName), liveVault)
		}
		if hasStagedBlobs {
			_ = os.RemoveAll(s.blobsDir)
			_ = moveIfExists(filepath.Join(rollbackDir, "blobs"), s.blobsDir)
		}
		_ = s.reopenLocked()
	}

	if err := copyFileAtomic(stagedMain, s.mainPath, 0o600); err != nil {
		rollback()
		return fmt.Errorf("store: copy main.db: %w", err)
	}
	if err := copyFileAtomic(stagedArch, s.archivePath, 0o600); err != nil {
		rollback()
		return fmt.Errorf("store: copy archive.db: %w", err)
	}
	if hasStagedVault {
		if err := copyFileAtomic(stagedVault, liveVault, 0o600); err != nil {
			rollback()
			return fmt.Errorf("store: copy vault.key: %w", err)
		}
	}
	if hasStagedBlobs {
		if err := copyDirContents(stagedBlobs, s.blobsDir); err != nil {
			rollback()
			return fmt.Errorf("store: copy blobs: %w", err)
		}
	} else {
		_ = os.MkdirAll(s.blobsDir, 0o700)
	}

	if err := s.reopenLocked(); err != nil {
		rollback()
		return fmt.Errorf("store: reopen restored databases: %w", err)
	}

	// Imported runners are offline until they reconnect; bump config_rev inline (we already hold s.mu).
	_, _ = s.mainDB.ExecContext(ctx, `UPDATE runners SET status = 'offline' WHERE status != 'offline'`)
	rev, _ := s.GetConfigRev(ctx)
	_, _ = s.mainDB.ExecContext(ctx, `
		INSERT INTO kv_settings (key, value_json, updated_at) VALUES ('config_rev', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at
	`, fmt.Sprintf("%d", rev+1), time.Now().UnixMilli())
	return nil
}

func (s *Store) reopenLocked() error {
	mainDB, err := openSQLite(s.mainPath, mainSchemaSQL)
	if err != nil {
		return err
	}
	archiveDB, err := openSQLite(s.archivePath, archiveSchemaSQL)
	if err != nil {
		_ = mainDB.Close()
		return err
	}
	applyMigrations(mainDB, archiveDB)
	vaultKey, err := loadOrCreateVaultKey(s.dataDir)
	if err != nil {
		_ = mainDB.Close()
		_ = archiveDB.Close()
		return err
	}
	s.mainDB = mainDB
	s.archiveDB = archiveDB
	s.vaultKey = vaultKey
	s.reopenMainReadDB()
	clear(s.sessionMaxSeq)
	return nil
}

func validateSQLiteFile(ctx context.Context, path string, requiredTables []string) error {
	dsn := fmt.Sprintf("file:%s?mode=ro", filepath.ToSlash(path))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	var integrity string
	if err := db.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&integrity); err != nil {
		return fmt.Errorf("quick_check failed: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(integrity), "ok") {
		return fmt.Errorf("sqlite integrity check failed: %s", integrity)
	}
	for _, tbl := range requiredTables {
		var name string
		if err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name); err != nil {
			return fmt.Errorf("missing table %q", tbl)
		}
	}
	return nil
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".restore.tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Chmod(dst, mode)
}

func copyDirContents(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return copyFileAtomic(path, target, 0o600)
	})
}
