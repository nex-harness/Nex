package memory

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/store"
)

// VitalityConfig controls differentiated decay, noise penalties, and tier demotion thresholds.
type VitalityConfig struct {
	HalfLifePreferenceDays   float64
	HalfLifeConventionDays   float64
	HalfLifeArchitectureDays float64
	HalfLifeFactDays         float64

	NoiseExposureMin       int     // Exposure count above which 0-hit / 0-reinforce memories incur fatigue
	NoiseDemoteExposure    int     // Hard exposure count with 0 hits/reinforcements to demote active -> dormant
	DormantThreshold       float64 // active -> dormant below this vitality score
	ArchiveDormantDays     float64 // Minimum days since last refTime before dormant -> archived
	ArchiveThreshold       float64 // dormant -> archived below this vitality score
	ArchiveRetentionDays   int     // Days archived/superseded memories stay before tombstone deletion (0 = forever)
	TombstoneRetentionDays int     // Days deleted tombstones stay for offline runner delta sync before physical GC
}

// DefaultVitalityConfig returns balanced aging defaults for a software engineering agent.
func DefaultVitalityConfig() VitalityConfig {
	return VitalityConfig{
		HalfLifePreferenceDays:   180,
		HalfLifeConventionDays:   90,
		HalfLifeArchitectureDays: 90,
		HalfLifeFactDays:         30,
		NoiseExposureMin:         12,
		NoiseDemoteExposure:      20,
		DormantThreshold:         0.35,
		ArchiveDormantDays:       90,
		ArchiveThreshold:         0.15,
		ArchiveRetentionDays:     60,
		TombstoneRetentionDays:   30,
	}
}

func (c VitalityConfig) baseHalfLifeDays(category string) float64 {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "preference":
		if c.HalfLifePreferenceDays > 0 {
			return c.HalfLifePreferenceDays
		}
		return 180
	case "convention":
		if c.HalfLifeConventionDays > 0 {
			return c.HalfLifeConventionDays
		}
		return 90
	case "architecture":
		if c.HalfLifeArchitectureDays > 0 {
			return c.HalfLifeArchitectureDays
		}
		return 90
	default:
		if c.HalfLifeFactDays > 0 {
			return c.HalfLifeFactDays
		}
		return 30
	}
}

// ReferenceTimestampMs returns the latest genuine utility timestamp for a memory.
// Exposure in a prompt index intentionally never refreshes this value.
func ReferenceTimestampMs(m store.MemoryRecord) int64 {
	ref := m.CreatedAt
	if m.LastHitAt > ref {
		ref = m.LastHitAt
	}
	if m.LastReinforcedAt > ref {
		ref = m.LastReinforcedAt
	}
	if ref == 0 {
		ref = m.UpdatedAt
	}
	return ref
}

// ComputeVitality calculates a transparent [0, 1] vitality score combining:
//  1. Category-specific half-life decay
//  2. Spaced reinforcement stretch (explicit hits and confirmations extend half-life)
//  3. Exposure fatigue penalty for frequently shown but never-used entries
//  4. Code anchor freshness penalty
//
// Pinned memories are exempt from decay and return 1.0 (unless already expired via explicit TTL).
func ComputeVitality(m store.MemoryRecord, now time.Time, cfg VitalityConfig) float64 {
	if now.IsZero() {
		now = time.Now()
	}
	nowMs := now.UnixMilli()
	if m.TTLExpiresAt > 0 && nowMs >= m.TTLExpiresAt {
		return 0
	}
	if m.Pinned {
		return 1.0
	}

	refMs := ReferenceTimestampMs(m)
	ageDays := 0.0
	if refMs > 0 && nowMs > refMs {
		ageDays = float64(nowMs-refMs) / float64(24*time.Hour/time.Millisecond)
	}

	baseHL := cfg.baseHalfLifeDays(m.Category)
	reinforcements := float64(m.ReinforceCount) + 0.5*float64(m.HitCount)
	if reinforcements < 0 {
		reinforcements = 0
	}
	effHL := baseHL * (1.0 + 0.6*math.Log(1.0+reinforcements))
	if effHL < 1 {
		effHL = 1
	}
	decay := math.Pow(0.5, ageDays/effHL)

	noiseFactor := 1.0
	minExp := cfg.NoiseExposureMin
	if minExp <= 0 {
		minExp = 12
	}
	if m.ExposureCount >= minExp && m.HitCount == 0 && m.ReinforceCount == 0 {
		noiseFactor = math.Max(0.25, 1.0-0.05*float64(m.ExposureCount-(minExp-1)))
	}

	anchorFactor := 1.0
	switch strings.TrimSpace(m.StaleReason) {
	case "anchor_missing":
		anchorFactor = 0.2
	case "anchor_changed":
		anchorFactor = 0.55
	case "contradicted":
		anchorFactor = 0.1
	}

	score := decay * noiseFactor * anchorFactor
	if score < 0 {
		return 0
	}
	if score > 1 {
		return 1
	}
	return score
}

// EvaluateLifecycle determines whether a memory should transition between active, dormant, archived, or deleted.
func EvaluateLifecycle(m store.MemoryRecord, now time.Time, cfg VitalityConfig) (nextStatus string, staleReason string, changed bool) {
	if now.IsZero() {
		now = time.Now()
	}
	nowMs := now.UnixMilli()
	status := m.Status
	if status == "" {
		status = store.MemoryStatusActive
	}
	if status == store.MemoryStatusDeleted {
		return status, m.StaleReason, false
	}

	// 1. Explicit TTL expiration overrides even active status.
	if m.TTLExpiresAt > 0 && nowMs >= m.TTLExpiresAt && status != store.MemoryStatusArchived && status != store.MemoryStatusSuperseded {
		return store.MemoryStatusArchived, "expired", true
	}

	// 2. Archived / Superseded retention window -> Tombstone deleted.
	if status == store.MemoryStatusArchived || status == store.MemoryStatusSuperseded {
		if cfg.ArchiveRetentionDays > 0 && !m.Pinned {
			ageMs := nowMs - m.UpdatedAt
			if ageMs > int64(cfg.ArchiveRetentionDays)*int64(24*time.Hour/time.Millisecond) {
				return store.MemoryStatusDeleted, m.StaleReason, true
			}
		}
		return status, m.StaleReason, false
	}

	// 3. Pinned memories never auto-demote or auto-archive.
	if m.Pinned {
		return status, m.StaleReason, false
	}

	v := ComputeVitality(m, now, cfg)
	refMs := ReferenceTimestampMs(m)
	ageDays := 0.0
	if refMs > 0 && nowMs > refMs {
		ageDays = float64(nowMs-refMs) / float64(24*time.Hour/time.Millisecond)
	}

	switch status {
	case store.MemoryStatusActive:
		demoteExp := cfg.NoiseDemoteExposure
		if demoteExp <= 0 {
			demoteExp = 20
		}
		if m.ExposureCount >= demoteExp && m.HitCount == 0 && m.ReinforceCount == 0 {
			return store.MemoryStatusDormant, "low_utility", true
		}
		thresh := cfg.DormantThreshold
		if thresh <= 0 {
			thresh = 0.35
		}
		if v < thresh {
			reason := m.StaleReason
			if reason == "" {
				reason = "decayed"
			}
			return store.MemoryStatusDormant, reason, true
		}
	case store.MemoryStatusDormant:
		archDays := cfg.ArchiveDormantDays
		if archDays <= 0 {
			archDays = 90
		}
		archThresh := cfg.ArchiveThreshold
		if archThresh <= 0 {
			archThresh = 0.15
		}
		if ageDays >= archDays && v < archThresh {
			reason := m.StaleReason
			if reason == "" {
				reason = "decayed"
			}
			return store.MemoryStatusArchived, reason, true
		}
	}

	return status, m.StaleReason, false
}

// SweepReport summarizes the result of a zero-LLM rule-based aging sweep.
type SweepReport struct {
	Scanned        int                  `json:"scanned"`
	DemotedDormant int                  `json:"demoted_dormant"`
	Archived       int                  `json:"archived"`
	Tombstoned     int                  `json:"tombstoned"`
	Purged         int64                `json:"purged"`
	ChangedRecords []store.MemoryRecord `json:"-"`
}

// RunSweep executes deterministic, zero-LLM memory aging transitions and tombstone GC.
func RunSweep(ctx context.Context, st *store.Store, now time.Time, cfg VitalityConfig) (SweepReport, error) {
	var rep SweepReport
	if st == nil {
		return rep, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	all, err := st.ListMemoriesFiltered(ctx, store.MemoryListFilter{
		IncludeAll: true,
	})
	if err != nil {
		return rep, err
	}
	rep.Scanned = len(all)
	nowMs := now.UnixMilli()

	for _, m := range all {
		nextStatus, reason, changed := EvaluateLifecycle(m, now, cfg)
		if !changed {
			continue
		}
		updated, ok, uErr := st.UpdateMemoryLifecycleStatus(ctx, m.ID, nextStatus, reason, m.Revision, nowMs)
		if uErr != nil || !ok || updated == nil {
			continue
		}
		rep.ChangedRecords = append(rep.ChangedRecords, *updated)
		switch nextStatus {
		case store.MemoryStatusDormant:
			rep.DemotedDormant++
		case store.MemoryStatusArchived:
			rep.Archived++
		case store.MemoryStatusDeleted:
			rep.Tombstoned++
		}
	}

	if cfg.TombstoneRetentionDays > 0 {
		cutoff := nowMs - int64(cfg.TombstoneRetentionDays)*int64(24*time.Hour/time.Millisecond)
		if purged, pErr := st.PurgeExpiredTombstones(ctx, cutoff); pErr == nil {
			rep.Purged = purged
		}
	}
	return rep, nil
}
