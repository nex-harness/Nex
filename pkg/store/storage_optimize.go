package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// StorageOptimizeResult summarizes lossless storage cleanup and reclamation performed by OptimizeStorage.
type StorageOptimizeResult struct {
	MicrocompactEventsCompacted int   `json:"microcompact_events_compacted"`
	MicrocompactBytesSaved      int64 `json:"microcompact_bytes_saved"`
	TelemetryBlobsDeduplicated  int   `json:"telemetry_blobs_deduplicated"`
	TraceBlobsSanitized         int   `json:"trace_blobs_sanitized"`
	TraceBytesSaved             int64 `json:"trace_bytes_saved"`
	OutboxRowsDeleted           int64 `json:"outbox_rows_deleted"`
	OrphanBlobsDeleted          int   `json:"orphan_blobs_deleted"`
	OrphanBlobBytesFreed        int64 `json:"orphan_blob_bytes_freed"`
	TotalBytesBefore            int64 `json:"total_bytes_before"`
	TotalBytesAfter             int64 `json:"total_bytes_after"`
	ReclaimedBytes              int64 `json:"reclaimed_bytes"`
}

// OptimizeStorage performs a safe, lossless cleanup across main.db, archive.db, and the CAS blob store:
//  1. Strips legacy full `compacted_messages` payloads from historical `microcompact` events
//     (preserving `pruned_tool_results`, `summary`, and every original message/tool_result event intact
//     so conversation viewing, FTS search, and replay remain 100% unaffected).
//  2. Removes redundant `messages` blob references in `turn_telemetry.breakdown_json` whenever
//     `raw_trace_blob_hash` already stores the turn snapshot, and strips inline base64 image payloads
//     from existing `raw_trace_blob_hash` blobs (originals remain untouched in `session_events`).
//  3. Deletes already-acknowledged `outbox_events` rows.
//  4. Reconciles `blob_refs` from all live references across main.db and archive.db and deletes
//     any unreferenced/orphan `.zst` blob files on disk.
//  5. Runs `VACUUM` on main.db and archive.db to return freed SQLite pages to the filesystem.
func (s *Store) OptimizeStorage(ctx context.Context) (*StorageOptimizeResult, error) {
	beforeUsage, err := s.ComputeStorageUsage(ctx)
	if err != nil {
		return nil, err
	}

	res := &StorageOptimizeResult{
		TotalBytesBefore: beforeUsage.TotalBytes,
	}

	// Step 1: Compact legacy microcompact events in both main.db and archive.db.
	if cnt, saved, err := s.compactLegacyMicrocompactEvents(ctx, s.mainDB); err != nil {
		return nil, fmt.Errorf("store: compact main microcompact events: %w", err)
	} else {
		res.MicrocompactEventsCompacted += cnt
		res.MicrocompactBytesSaved += saved
	}
	if cnt, saved, err := s.compactLegacyMicrocompactEvents(ctx, s.archiveDB); err != nil {
		return nil, fmt.Errorf("store: compact archive microcompact events: %w", err)
	} else {
		res.MicrocompactEventsCompacted += cnt
		res.MicrocompactBytesSaved += saved
	}

	// Step 2: Deduplicate breakdown `messages` blob refs and strip base64 image blobs from raw traces.
	if deduped, sanitized, saved, err := s.optimizeTurnTelemetryBlobs(ctx, s.mainDB); err != nil {
		return nil, fmt.Errorf("store: optimize main telemetry blobs: %w", err)
	} else {
		res.TelemetryBlobsDeduplicated += deduped
		res.TraceBlobsSanitized += sanitized
		res.TraceBytesSaved += saved
	}
	if deduped, sanitized, saved, err := s.optimizeTurnTelemetryBlobs(ctx, s.archiveDB); err != nil {
		return nil, fmt.Errorf("store: optimize archive telemetry blobs: %w", err)
	} else {
		res.TelemetryBlobsDeduplicated += deduped
		res.TraceBlobsSanitized += sanitized
		res.TraceBytesSaved += saved
	}

	// Step 3: Prune acknowledged outbox_events rows.
	if r, err := s.mainDB.ExecContext(ctx, `DELETE FROM outbox_events WHERE acked = 1`); err == nil {
		if n, _ := r.RowsAffected(); n > 0 {
			res.OutboxRowsDeleted = n
		}
	}

	// Step 4: Reconcile blob_refs and sweep orphaned .zst files on disk.
	orphanCnt, orphanBytes, err := s.reconcileAndSweepOrphanBlobs(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: reconcile orphan blobs: %w", err)
	}
	res.OrphanBlobsDeleted = orphanCnt
	res.OrphanBlobBytesFreed = orphanBytes

	// Step 5: Reclaim freed SQLite pages back to disk.
	s.mu.Lock()
	s.closeMainReadDB()
	_, _ = s.mainDB.ExecContext(ctx, `VACUUM`)
	_, _ = s.mainDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	s.reopenMainReadDB()
	_, _ = s.archiveDB.ExecContext(ctx, `VACUUM`)
	_, _ = s.archiveDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	s.mu.Unlock()

	if afterUsage, err := s.ComputeStorageUsage(ctx); err == nil {
		res.TotalBytesAfter = afterUsage.TotalBytes
		if res.TotalBytesBefore > res.TotalBytesAfter {
			res.ReclaimedBytes = res.TotalBytesBefore - res.TotalBytesAfter
		}
	}
	return res, nil
}

// compactLegacyMicrocompactEvents removes the legacy duplicated `compacted_messages` snapshot
// from `microcompact` compaction events while preserving any `pruned_tool_results` delta
// (deriving it from `compacted_messages` when missing so model context replay keeps pruned outputs).
func (s *Store) compactLegacyMicrocompactEvents(ctx context.Context, db *sql.DB) (int, int64, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT session_id, seq, payload_json
		FROM session_events
		WHERE event_type = 'compaction'
		  AND instr(payload_json, '"compacted_messages"') > 0
		  AND instr(payload_json, '"microcompact"') > 0
	`)
	if err != nil {
		return 0, 0, err
	}
	type candidate struct {
		sessionID string
		seq       uint64
		payload   string
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if rows.Scan(&c.sessionID, &c.seq, &c.payload) == nil {
			cands = append(cands, c)
		}
	}
	rows.Close()

	if len(cands) == 0 {
		return 0, 0, nil
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `UPDATE session_events SET payload_json = ? WHERE session_id = ? AND seq = ?`)
	if err != nil {
		return 0, 0, err
	}
	defer stmt.Close()

	var count int
	var bytesSaved int64
	for _, c := range cands {
		var obj map[string]any
		if err := json.Unmarshal([]byte(c.payload), &obj); err != nil {
			continue
		}
		if reason, _ := obj["reason"].(string); reason != "microcompact" {
			continue
		}
		cmRaw, hasCM := obj["compacted_messages"]
		if !hasCM || cmRaw == nil {
			continue
		}
		// Preserve any pruned tool_result placeholders as a lightweight pruned_tool_results delta
		// if not already recorded on the event.
		if _, hasDelta := obj["pruned_tool_results"]; !hasDelta {
			if pruned := extractPrunedToolResultsFromMessages(cmRaw); len(pruned) > 0 {
				obj["pruned_tool_results"] = pruned
			}
		}
		delete(obj, "compacted_messages")
		newBytes, err := json.Marshal(obj)
		if err != nil || len(newBytes) >= len(c.payload) {
			continue
		}
		if _, err := stmt.ExecContext(ctx, string(newBytes), c.sessionID, c.seq); err != nil {
			return 0, 0, err
		}
		count++
		bytesSaved += int64(len(c.payload) - len(newBytes))
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return count, bytesSaved, nil
}

// extractPrunedToolResultsFromMessages scans a legacy compacted_messages slice for
// tool_result entries replaced with "[Compacted tool output ...]" placeholders.
func extractPrunedToolResultsFromMessages(cmRaw any) map[string]string {
	msgs, ok := cmRaw.([]any)
	if !ok {
		return nil
	}
	pruned := make(map[string]string)
	for _, item := range msgs {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		if role != "tool" {
			continue
		}
		tcID, _ := m["tool_call_id"].(string)
		if tcID == "" {
			continue
		}
		blocks, _ := m["content"].([]any)
		if len(blocks) != 1 {
			continue
		}
		blk, ok := blocks[0].(map[string]any)
		if !ok {
			continue
		}
		txt, _ := blk["text"].(string)
		if strings.HasPrefix(txt, "[Compacted tool output") {
			pruned[tcID] = txt
		}
	}
	return pruned
}

// optimizeTurnTelemetryBlobs cleans up legacy telemetry rows:
//  1. Clears redundant `messages` blob_hash from `breakdown_json` when `raw_trace_blob_hash` is set.
//  2. Rewrites any `raw_trace_blob_hash` blob containing inline base64 image `data_b64` payloads
//     into a sanitized blob with `data_b64` stripped, updating both `turn_telemetry` and matching
//     `session_events.blob_hashes_json` references.
func (s *Store) optimizeTurnTelemetryBlobs(ctx context.Context, db *sql.DB) (deduped int, sanitized int, bytesSaved int64, err error) {
	type telRow struct {
		id         string
		sessionID  string
		breakdown  string
		rawTraceH  string
		sysPromptH string
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, session_id, breakdown_json, raw_trace_blob_hash, system_prompt_blob_hash
		FROM turn_telemetry
	`)
	if err != nil {
		return 0, 0, 0, err
	}
	var list []telRow
	for rows.Next() {
		var r telRow
		if rows.Scan(&r.id, &r.sessionID, &r.breakdown, &r.rawTraceH, &r.sysPromptH) == nil {
			list = append(list, r)
		}
	}
	rows.Close()

	if len(list) == 0 {
		return 0, 0, 0, nil
	}

	// Cache oldHash -> newHash (empty string means already clean or missing on disk).
	sanitizedMap := make(map[string]string)
	droppedHashes := make(map[string]struct{})
	replacedHashes := make(map[string]string)

	type rowUpdate struct {
		id           string
		newBreakdown string
		newRawTrace  string
	}
	var updates []rowUpdate

	for _, r := range list {
		changed := false
		newBreakdown := r.breakdown
		newRawTrace := r.rawTraceH

		// 1. Strip redundant CatMessages blob_hash when raw_trace_blob_hash is available.
		if r.rawTraceH != "" && strings.Contains(r.breakdown, `"messages"`) && strings.Contains(r.breakdown, `"blob_hash"`) {
			var items []ContextCategoryItem
			if uErr := json.Unmarshal([]byte(r.breakdown), &items); uErr == nil {
				itemChanged := false
				for i := range items {
					if items[i].Category == "messages" && items[i].BlobHash != "" {
						droppedHashes[items[i].BlobHash] = struct{}{}
						items[i].BlobHash = ""
						itemChanged = true
						deduped++
					}
				}
				if itemChanged {
					if b, mErr := json.Marshal(items); mErr == nil {
						newBreakdown = string(b)
						changed = true
					}
				}
			}
		}

		// 2. Sanitize raw_trace blob if it still embeds base64 image payloads.
		if r.rawTraceH != "" {
			mapped, seen := sanitizedMap[r.rawTraceH]
			if !seen {
				newH, saved := s.maybeSanitizeTraceBlob(ctx, r.rawTraceH)
				sanitizedMap[r.rawTraceH] = newH
				mapped = newH
				if newH != "" && newH != r.rawTraceH {
					sanitized++
					bytesSaved += saved
				}
			}
			if mapped != "" && mapped != r.rawTraceH {
				replacedHashes[r.rawTraceH] = mapped
				newRawTrace = mapped
				changed = true
			}
		}

		if changed {
			updates = append(updates, rowUpdate{
				id:           r.id,
				newBreakdown: newBreakdown,
				newRawTrace:  newRawTrace,
			})
		}
	}

	if len(updates) == 0 {
		return 0, 0, 0, nil
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `UPDATE turn_telemetry SET breakdown_json = ?, raw_trace_blob_hash = ? WHERE id = ?`)
	if err != nil {
		return 0, 0, 0, err
	}
	defer stmt.Close()

	for _, u := range updates {
		if _, err := stmt.ExecContext(ctx, u.newBreakdown, u.newRawTrace, u.id); err != nil {
			return 0, 0, 0, err
		}
	}

	// Update session_events.blob_hashes_json (and turn_end payload_json telemetry hashes) so
	// stale/dropped CatMessages and unsanitized raw_trace hashes are no longer pinned by events.
	if len(droppedHashes) > 0 || len(replacedHashes) > 0 {
		evRows, qErr := tx.QueryContext(ctx, `
			SELECT session_id, seq, event_type, payload_json, blob_hashes_json
			FROM session_events
			WHERE blob_hashes_json != '' AND blob_hashes_json != '[]'
		`)
		if qErr == nil {
			type evUpdate struct {
				sessionID string
				seq       uint64
				payload   string
				blobsJSON string
			}
			var evUpdates []evUpdate
			for evRows.Next() {
				var sid, evType, payload, blobsStr string
				var seq uint64
				if evRows.Scan(&sid, &seq, &evType, &payload, &blobsStr) != nil {
					continue
				}
				var hs []string
				if json.Unmarshal([]byte(blobsStr), &hs) != nil || len(hs) == 0 {
					continue
				}
				evChanged := false
				newHs := make([]string, 0, len(hs))
				seenH := make(map[string]struct{}, len(hs))
				for _, h := range hs {
					if _, drop := droppedHashes[h]; drop {
						evChanged = true
						continue
					}
					if rep, ok := replacedHashes[h]; ok {
						h = rep
						evChanged = true
					}
					if _, dup := seenH[h]; !dup {
						seenH[h] = struct{}{}
						newHs = append(newHs, h)
					}
				}
				if !evChanged {
					continue
				}
				newPayload := payload
				if evType == "turn_end" {
					newPayload = rewriteTurnEndPayloadHashes(payload, droppedHashes, replacedHashes)
				}
				nb, _ := json.Marshal(newHs)
				evUpdates = append(evUpdates, evUpdate{
					sessionID: sid,
					seq:       seq,
					payload:   newPayload,
					blobsJSON: string(nb),
				})
			}
			evRows.Close()

			if len(evUpdates) > 0 {
				evStmt, pErr := tx.PrepareContext(ctx, `UPDATE session_events SET payload_json = ?, blob_hashes_json = ? WHERE session_id = ? AND seq = ?`)
				if pErr == nil {
					for _, eu := range evUpdates {
						_, _ = evStmt.ExecContext(ctx, eu.payload, eu.blobsJSON, eu.sessionID, eu.seq)
					}
					evStmt.Close()
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, 0, err
	}
	return deduped, sanitized, bytesSaved, nil
}

// rewriteTurnEndPayloadHashes keeps turn_end event payload telemetry hashes in sync
// with updated turn_telemetry rows after deduplication/sanitization.
func rewriteTurnEndPayloadHashes(payload string, dropped map[string]struct{}, replaced map[string]string) string {
	var obj map[string]any
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return payload
	}
	tel, ok := obj["telemetry"].(map[string]any)
	if !ok {
		return payload
	}
	changed := false
	if rh, _ := tel["raw_trace_blob_hash"].(string); rh != "" {
		if rep, ok := replaced[rh]; ok {
			tel["raw_trace_blob_hash"] = rep
			changed = true
		}
	}
	if bd, ok := tel["breakdown"].([]any); ok {
		for _, item := range bd {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if bh, _ := m["blob_hash"].(string); bh != "" {
				if _, drop := dropped[bh]; drop {
					delete(m, "blob_hash")
					changed = true
				} else if rep, ok := replaced[bh]; ok {
					m["blob_hash"] = rep
					changed = true
				}
			}
		}
	}
	if !changed {
		return payload
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return payload
	}
	return string(out)
}

// maybeSanitizeTraceBlob loads a raw_trace blob from CAS, checks if it embeds any non-empty
// base64 image payloads (`"data_b64"`), and if so writes a sanitized replacement blob.
// Returns (newHash, diskBytesSaved) or ("", 0) if no rewrite is needed.
func (s *Store) maybeSanitizeTraceBlob(ctx context.Context, hash string) (string, int64) {
	oldPath := s.blobFilePath(hash)
	oldInfo, err := os.Stat(oldPath)
	if err != nil {
		return "", 0
	}
	raw, mime, err := s.GetBlob(ctx, hash)
	if err != nil || len(raw) == 0 {
		return "", 0
	}
	if !strings.Contains(string(raw), `"data_b64"`) {
		return "", 0
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", 0
	}
	stripped := false
	stripDataB64InPlace(doc, &stripped)
	if !stripped {
		return "", 0
	}
	cleaned, err := json.Marshal(doc)
	if err != nil {
		return "", 0
	}
	if mime == "" {
		mime = "application/json"
	}
	newHash, _, err := s.PutBlob(ctx, cleaned, mime, 0)
	if err != nil || newHash == "" || newHash == hash {
		return "", 0
	}
	var newDiskSize int64
	if ni, err := os.Stat(s.blobFilePath(newHash)); err == nil {
		newDiskSize = ni.Size()
	}
	saved := oldInfo.Size() - newDiskSize
	if saved < 0 {
		saved = 0
	}
	return newHash, saved
}

func stripDataB64InPlace(v any, stripped *bool) {
	switch cur := v.(type) {
	case map[string]any:
		if b64, ok := cur["data_b64"].(string); ok && b64 != "" {
			delete(cur, "data_b64")
			*stripped = true
		}
		for _, child := range cur {
			stripDataB64InPlace(child, stripped)
		}
	case []any:
		for _, item := range cur {
			stripDataB64InPlace(item, stripped)
		}
	}
}

// reconcileAndSweepOrphanBlobs computes the exact set of live blob reference counts across
// main.db (session_events, turn_telemetry, file_checkpoints) and archive.db (session_events,
// turn_telemetry), updates blob_refs accordingly, and deletes any unreferenced .zst files on disk.
func (s *Store) reconcileAndSweepOrphanBlobs(ctx context.Context) (int, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	refCounts := make(map[string]int)
	collectDBRefs := func(db *sql.DB, includeCheckpoints bool) error {
		rows, err := db.QueryContext(ctx, `
			SELECT blob_hashes_json FROM session_events
			WHERE blob_hashes_json != '' AND blob_hashes_json != '[]'
		`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var raw string
			if rows.Scan(&raw) == nil {
				var hs []string
				_ = json.Unmarshal([]byte(raw), &hs)
				for _, h := range hs {
					if h != "" {
						refCounts[h]++
					}
				}
			}
		}
		rows.Close()

		telRows, err := db.QueryContext(ctx, `
			SELECT system_prompt_blob_hash, raw_trace_blob_hash, breakdown_json FROM turn_telemetry
		`)
		if err != nil {
			return err
		}
		for telRows.Next() {
			var sysH, rawH, bdStr string
			if telRows.Scan(&sysH, &rawH, &bdStr) == nil {
				if sysH != "" {
					refCounts[sysH]++
				}
				if rawH != "" {
					refCounts[rawH]++
				}
				if bdStr != "" && bdStr != "[]" {
					var items []ContextCategoryItem
					_ = json.Unmarshal([]byte(bdStr), &items)
					for _, it := range items {
						if it.BlobHash != "" {
							refCounts[it.BlobHash]++
						}
					}
				}
			}
		}
		telRows.Close()

		if includeCheckpoints {
			cpRows, err := db.QueryContext(ctx, `SELECT blob_hash FROM file_checkpoints WHERE blob_hash != ''`)
			if err != nil {
				return err
			}
			for cpRows.Next() {
				var h string
				if cpRows.Scan(&h) == nil && h != "" {
					refCounts[h]++
				}
			}
			cpRows.Close()
		}
		return nil
	}

	if err := collectDBRefs(s.mainDB, true); err != nil {
		return 0, 0, err
	}
	if err := collectDBRefs(s.archiveDB, false); err != nil {
		return 0, 0, err
	}

	// Walk all blob files on disk and delete unreferenced ones.
	var deletedCount int
	var freedBytes int64
	diskSizes := make(map[string]int64)
	_ = filepath.WalkDir(s.blobsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".zst") {
			return nil
		}
		hash := strings.TrimSuffix(name, ".zst")
		var sz int64
		if fi, err := d.Info(); err == nil {
			sz = fi.Size()
		}
		if refCounts[hash] <= 0 {
			if err := os.Remove(path); err == nil {
				deletedCount++
				freedBytes += sz
			}
			return nil
		}
		diskSizes[hash] = sz
		return nil
	})

	// Clean up empty shard directories under blobsDir.
	if entries, err := os.ReadDir(s.blobsDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				sub := filepath.Join(s.blobsDir, e.Name())
				if subEntries, err := os.ReadDir(sub); err == nil && len(subEntries) == 0 {
					_ = os.Remove(sub)
				}
			}
		}
	}

	// Reconcile blob_refs table so ref_count matches reality and dead rows are removed.
	tx, err := s.mainDB.BeginTx(ctx, nil)
	if err != nil {
		return deletedCount, freedBytes, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `UPDATE blob_refs SET ref_count = 0`); err != nil {
		return deletedCount, freedBytes, err
	}
	updStmt, err := tx.PrepareContext(ctx, `UPDATE blob_refs SET ref_count = ? WHERE hash = ?`)
	if err != nil {
		return deletedCount, freedBytes, err
	}
	for h, cnt := range refCounts {
		_, _ = updStmt.ExecContext(ctx, cnt, h)
	}
	updStmt.Close()
	if _, err := tx.ExecContext(ctx, `DELETE FROM blob_refs WHERE ref_count <= 0`); err != nil {
		return deletedCount, freedBytes, err
	}
	if err := tx.Commit(); err != nil {
		return deletedCount, freedBytes, err
	}
	return deletedCount, freedBytes, nil
}
