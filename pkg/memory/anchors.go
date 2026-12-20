package memory

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/store"
)

// AnchorCheckResult reports whether a memory's anchored workspace files are missing or significantly modified.
type AnchorCheckResult struct {
	MemoryID    string
	StaleReason string // "" (healthy) | "anchor_missing" | "anchor_changed"
}

// CheckWorkspaceAnchors inspects local files referenced by `m.Anchors` without running any LLM calls.
//   - If ALL anchored paths no longer exist in the workspace (or git root), returns "anchor_missing".
//   - If an anchored file was modified more than 24 hours after the memory's last verification/reinforcement,
//     returns "anchor_changed".
func CheckWorkspaceAnchors(workspacePath string, memories []store.MemoryRecord) []AnchorCheckResult {
	ws := strings.TrimSpace(workspacePath)
	if ws == "" || len(memories) == 0 {
		return nil
	}
	root := store.FindGitRoot(ws)
	if root == "" {
		root = ws
	}

	var results []AnchorCheckResult
	for _, m := range memories {
		if m.Scope != "project" || len(m.Anchors) == 0 || m.Status == store.MemoryStatusDeleted {
			continue
		}
		verifiedAt := m.LastVerifiedAt
		if verifiedAt == 0 {
			verifiedAt = ReferenceTimestampMs(m)
		}

		existingCount := 0
		changedCount := 0
		for _, rawAnchor := range m.Anchors {
			a := strings.TrimSpace(rawAnchor)
			if a == "" {
				continue
			}
			var full string
			if filepath.IsAbs(a) {
				full = filepath.Clean(a)
			} else {
				// Try relative to git root first, then workspace dir.
				cand := filepath.Join(root, a)
				if _, err := os.Stat(cand); err == nil {
					full = cand
				} else {
					full = filepath.Join(ws, a)
				}
			}
			info, err := os.Stat(full)
			if err != nil {
				continue
			}
			existingCount++
			if verifiedAt > 0 && info.ModTime().UnixMilli() > verifiedAt+int64(24*time.Hour/time.Millisecond) {
				changedCount++
			}
		}

		stale := ""
		if existingCount == 0 {
			stale = "anchor_missing"
		} else if changedCount > 0 {
			stale = "anchor_changed"
		}
		if stale != m.StaleReason && (stale != "" || m.StaleReason == "anchor_missing" || m.StaleReason == "anchor_changed") {
			results = append(results, AnchorCheckResult{
				MemoryID:    m.ID,
				StaleReason: stale,
			})
		}
	}
	return results
}
