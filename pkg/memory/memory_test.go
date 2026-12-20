package memory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/store"
)

func TestVitalityDecaySpacedReinforcementAndPenalties(t *testing.T) {
	cfg := DefaultVitalityConfig()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	// 1. Fact (30d half-life) vs Preference (180d half-life) at 60 days old.
	fact60d := store.MemoryRecord{
		ID:        "mem_fact",
		Category:  "fact",
		Status:    store.MemoryStatusActive,
		CreatedAt: now.Add(-60 * 24 * time.Hour).UnixMilli(),
	}
	pref60d := store.MemoryRecord{
		ID:        "mem_pref",
		Category:  "preference",
		Status:    store.MemoryStatusActive,
		CreatedAt: now.Add(-60 * 24 * time.Hour).UnixMilli(),
	}
	vFact := ComputeVitality(fact60d, now, cfg)
	vPref := ComputeVitality(pref60d, now, cfg)
	if !(vFact < 0.30 && vPref > 0.75) {
		t.Fatalf("expected 60d fact to decay faster than preference: vFact=%.3f vPref=%.3f", vFact, vPref)
	}

	// 2. Spaced reinforcement stretches effective half-life.
	factReinforced := fact60d
	factReinforced.ReinforceCount = 4
	vFactReinf := ComputeVitality(factReinforced, now, cfg)
	if vFactReinf <= vFact+0.15 {
		t.Fatalf("expected reinforcement to extend half-life: vFact=%.3f vFactReinf=%.3f", vFact, vFactReinf)
	}

	// 3. Pinned memory never decays and never auto-demotes.
	pinnedOld := fact60d
	pinnedOld.Pinned = true
	if v := ComputeVitality(pinnedOld, now, cfg); v != 1.0 {
		t.Fatalf("expected pinned vitality=1.0, got %.3f", v)
	}
	if _, _, changed := EvaluateLifecycle(pinnedOld, now, cfg); changed {
		t.Fatalf("expected pinned memory to stay active")
	}

	// 4. High exposure with 0 hits/reinforcements demotes active -> dormant.
	noisy := store.MemoryRecord{
		ID:            "mem_noisy",
		Category:      "preference",
		Status:        store.MemoryStatusActive,
		ExposureCount: 22,
		CreatedAt:     now.Add(-5 * 24 * time.Hour).UnixMilli(),
	}
	nextStatus, reason, changed := EvaluateLifecycle(noisy, now, cfg)
	if !changed || nextStatus != store.MemoryStatusDormant || reason != "low_utility" {
		t.Fatalf("expected noisy entry to demote to dormant/low_utility, got status=%s reason=%s changed=%v", nextStatus, reason, changed)
	}

	// 5. Expired TTL goes directly to archived.
	expiring := store.MemoryRecord{
		ID:           "mem_ttl",
		Category:     "fact",
		Status:       store.MemoryStatusActive,
		Pinned:       true,
		TTLExpiresAt: now.Add(-1 * time.Hour).UnixMilli(),
		CreatedAt:    now.Add(-2 * 24 * time.Hour).UnixMilli(),
	}
	nextStatus, reason, changed = EvaluateLifecycle(expiring, now, cfg)
	if !changed || nextStatus != store.MemoryStatusArchived || reason != "expired" {
		t.Fatalf("expected expired TTL to archive, got status=%s reason=%s changed=%v", nextStatus, reason, changed)
	}
}

func TestRunSweepTransitions(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now()
	// Old fact -> should demote active -> dormant.
	oldFact, err := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:        "mem_old_fact",
		Scope:     "global",
		Category:  "fact",
		Title:     "Old temp note",
		Content:   "Staging server was down.",
		CreatedAt: now.Add(-80 * 24 * time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = oldFact

	// Expired TTL -> archived.
	_, err = st.UpsertMemory(ctx, store.MemoryRecord{
		ID:           "mem_exp",
		Scope:        "global",
		Category:     "fact",
		Title:        "Release freeze",
		Content:      "Freeze deploys this week.",
		TTLExpiresAt: now.Add(-10 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Fresh pinned preference -> stays active.
	_, err = st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_pin",
		Scope:    "global",
		Category: "preference",
		Title:    "Keep pure Go",
		Content:  "Always keep CGO_ENABLED=0.",
		Pinned:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	rep, err := RunSweep(ctx, st, now, DefaultVitalityConfig())
	if err != nil {
		t.Fatalf("RunSweep failed: %v", err)
	}
	if rep.DemotedDormant != 1 || rep.Archived != 1 {
		t.Fatalf("unexpected sweep report: %+v", rep)
	}

	mOld, _ := st.GetMemory(ctx, "mem_old_fact")
	mExp, _ := st.GetMemory(ctx, "mem_exp")
	mPin, _ := st.GetMemory(ctx, "mem_pin")
	if mOld.Status != store.MemoryStatusDormant {
		t.Fatalf("expected mem_old_fact dormant, got %s", mOld.Status)
	}
	if mExp.Status != store.MemoryStatusArchived || mExp.StaleReason != "expired" {
		t.Fatalf("expected mem_exp archived/expired, got %s/%s", mExp.Status, mExp.StaleReason)
	}
	if mPin.Status != store.MemoryStatusActive {
		t.Fatalf("expected mem_pin active, got %s", mPin.Status)
	}
}

type stubEmbedder struct{}

func (stubEmbedder) ModelKey() string { return "stub/embed-v1" }
func (stubEmbedder) Dimensions() int  { return 2 }
func (stubEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, s := range texts {
		ls := strings.ToLower(s)
		if strings.Contains(ls, "container") || strings.Contains(ls, "docker") || strings.Contains(ls, "k8s") {
			out[i] = []float32{1, 0}
		} else {
			out[i] = []float32{0, 1}
		}
	}
	return out, nil
}

func TestHybridRetrieverWithReservedEmbedderInterface(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ret := NewHybridRetriever(st, DefaultVitalityConfig(), stubEmbedder{}, nil)
	m1, _ := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_docker",
		Scope:    "global",
		Category: "convention",
		Title:    "Docker image build",
		Content:  "Use multi-stage Alpine Dockerfile for releases.",
	})
	_ = ret.Index(ctx, m1)
	m2, _ := st.UpsertMemory(ctx, store.MemoryRecord{
		ID:       "mem_font",
		Scope:    "global",
		Category: "preference",
		Title:    "Editor font",
		Content:  "Prefer JetBrains Mono.",
	})
	_ = ret.Index(ctx, m2)

	// Query "container" has 0 lexical overlap with "Docker image build", but semantic embedder matches it!
	hits, err := ret.Search(ctx, QueryOptions{
		Query:          "container",
		IncludeDormant: true,
		Limit:          5,
	})
	if err != nil {
		t.Fatalf("HybridRetriever.Search failed: %v", err)
	}
	if len(hits) == 0 || hits[0].Record.ID != "mem_docker" || hits[0].Semantic < 0.99 {
		t.Fatalf("expected semantic match mem_docker, got %+v", hits)
	}
}

func TestCheckWorkspaceAnchors(t *testing.T) {
	ws := t.TempDir()
	keepFile := filepath.Join(ws, "Makefile")
	if err := os.WriteFile(keepFile, []byte("all:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Make keepFile look newly modified relative to an old memory.
	oldTime := time.Now().Add(-72 * time.Hour).UnixMilli()
	mems := []store.MemoryRecord{
		{
			ID:             "mem_missing",
			Scope:          "project",
			Status:         store.MemoryStatusActive,
			Anchors:        []string{"does/not/exist.go"},
			LastVerifiedAt: oldTime,
		},
		{
			ID:             "mem_changed",
			Scope:          "project",
			Status:         store.MemoryStatusActive,
			Anchors:        []string{"Makefile"},
			LastVerifiedAt: oldTime,
		},
	}
	res := CheckWorkspaceAnchors(ws, mems)
	if len(res) != 2 {
		t.Fatalf("expected 2 anchor alerts, got %+v", res)
	}
	got := map[string]string{}
	for _, r := range res {
		got[r.MemoryID] = r.StaleReason
	}
	if got["mem_missing"] != "anchor_missing" || got["mem_changed"] != "anchor_changed" {
		t.Fatalf("unexpected anchor results: %+v", got)
	}
}
