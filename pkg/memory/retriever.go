package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/store"
)

// QueryOptions specifies scoped, vitality-aware memory retrieval parameters.
type QueryOptions struct {
	WorkspacePath   string
	ProjectKey      string
	Query           string
	Categories      []string
	IncludeDormant  bool
	IncludeArchived bool
	Limit           int
}

// ScoredMemory pairs a memory record with its composite retrieval and vitality scores.
type ScoredMemory struct {
	Record   store.MemoryRecord `json:"record"`
	Score    float64            `json:"score"`
	Lexical  float64            `json:"lexical"`
	Semantic float64            `json:"semantic,omitempty"`
	Vitality float64            `json:"vitality"`
}

// Retriever is the unified memory search abstraction used by tools, prompt builders, and APIs.
type Retriever interface {
	Search(ctx context.Context, opts QueryOptions) ([]ScoredMemory, error)
	Index(ctx context.Context, rec store.MemoryRecord) error
	Remove(ctx context.Context, memoryID string) error
}

// Embedder is a reserved plug-in interface for optional semantic embeddings (OpenAI, Gemini, local Ollama/ONNX, etc.).
type Embedder interface {
	ModelKey() string
	Dimensions() int
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// VectorIndex is a reserved plug-in interface for vector storage and cosine similarity search.
type VectorIndex interface {
	Upsert(ctx context.Context, memoryID, modelKey, contentSHA string, vec []float32) error
	Delete(ctx context.Context, memoryID string) error
	Search(ctx context.Context, modelKey string, queryVec []float32, candidateIDs []string, topK int) (map[string]float64, error)
}

// FTSRetriever is the default zero-dependency pure-Go retriever backed by SQLite FTS5 + BM25 + Vitality scoring.
type FTSRetriever struct {
	st  *store.Store
	cfg VitalityConfig
	now func() time.Time
}

// NewFTSRetriever constructs the default SQLite FTS5 + Vitality retriever.
func NewFTSRetriever(st *store.Store, cfg VitalityConfig) *FTSRetriever {
	return &FTSRetriever{
		st:  st,
		cfg: cfg,
		now: time.Now,
	}
}

func (r *FTSRetriever) Search(ctx context.Context, opts QueryOptions) ([]ScoredMemory, error) {
	if r == nil || r.st == nil {
		return nil, nil
	}
	limit := opts.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	statuses := []string{store.MemoryStatusActive}
	if opts.IncludeDormant {
		statuses = append(statuses, store.MemoryStatusDormant)
	}
	if opts.IncludeArchived {
		statuses = append(statuses, store.MemoryStatusArchived, store.MemoryStatusSuperseded)
	}

	// Fetch a slightly wider candidate pool from FTS5 before blending with vitality & scope weights.
	poolLimit := limit * 3
	if poolLimit < 30 {
		poolLimit = 30
	}
	if poolLimit > 200 {
		poolLimit = 200
	}

	hits, err := r.st.SearchMemoriesFTS(ctx, opts.WorkspacePath, opts.ProjectKey, opts.Query, statuses, poolLimit)
	if err != nil {
		return nil, err
	}

	catFilter := make(map[string]bool, len(opts.Categories))
	for _, c := range opts.Categories {
		c = strings.ToLower(strings.TrimSpace(c))
		if c != "" {
			catFilter[c] = true
		}
	}

	now := r.now()
	targetPK := strings.TrimSpace(opts.ProjectKey)
	if targetPK == "" && strings.TrimSpace(opts.WorkspacePath) != "" {
		targetPK = store.ResolveProjectKey(opts.WorkspacePath)
	}

	out := make([]ScoredMemory, 0, len(hits))
	for _, h := range hits {
		if len(catFilter) > 0 && !catFilter[strings.ToLower(h.Record.Category)] {
			continue
		}
		v := ComputeVitality(h.Record, now, r.cfg)
		scopeBoost := 0.0
		if h.Record.Pinned {
			scopeBoost += 0.6
		}
		if targetPK != "" && h.Record.Scope == "project" && h.Record.ProjectKey == targetPK {
			scopeBoost += 0.4
		}
		if scopeBoost > 1.0 {
			scopeBoost = 1.0
		}

		// Slight penalty for dormant/archived items so active memories rank ahead on ties.
		statusFactor := 1.0
		if h.Record.Status == store.MemoryStatusDormant {
			statusFactor = 0.88
		} else if h.Record.Status == store.MemoryStatusArchived || h.Record.Status == store.MemoryStatusSuperseded {
			statusFactor = 0.65
		}

		var score float64
		if strings.TrimSpace(opts.Query) == "" {
			score = (0.75*v + 0.25*scopeBoost) * statusFactor
		} else {
			score = (0.65*h.LexicalScore + 0.25*v + 0.10*scopeBoost) * statusFactor
		}
		out = append(out, ScoredMemory{
			Record:   h.Record,
			Score:    score,
			Lexical:  h.LexicalScore,
			Vitality: v,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		if math.Abs(out[i].Score-out[j].Score) > 1e-6 {
			return out[i].Score > out[j].Score
		}
		return out[i].Record.UpdatedAt > out[j].Record.UpdatedAt
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Index is a no-op for FTSRetriever because Store maintains memories_fts transactionally.
func (r *FTSRetriever) Index(_ context.Context, _ store.MemoryRecord) error { return nil }

// Remove is a no-op for FTSRetriever because Store removes memories_fts transactionally.
func (r *FTSRetriever) Remove(_ context.Context, _ string) error { return nil }

// SQLiteVectorIndex is the default pure-Go VectorIndex backed by the memory_embeddings SQLite table.
type SQLiteVectorIndex struct {
	st *store.Store
}

func NewSQLiteVectorIndex(st *store.Store) *SQLiteVectorIndex {
	return &SQLiteVectorIndex{st: st}
}

func (idx *SQLiteVectorIndex) Upsert(ctx context.Context, memoryID, modelKey, contentSHA string, vec []float32) error {
	if idx == nil || idx.st == nil || len(vec) == 0 {
		return nil
	}
	return idx.st.UpsertMemoryEmbedding(ctx, store.MemoryEmbeddingRecord{
		MemoryID:   memoryID,
		ModelKey:   modelKey,
		Dims:       len(vec),
		Vector:     vec,
		ContentSHA: contentSHA,
	})
}

func (idx *SQLiteVectorIndex) Delete(ctx context.Context, memoryID string) error {
	if idx == nil || idx.st == nil {
		return nil
	}
	return idx.st.DeleteMemoryEmbedding(ctx, memoryID)
}

func (idx *SQLiteVectorIndex) Search(ctx context.Context, modelKey string, queryVec []float32, candidateIDs []string, topK int) (map[string]float64, error) {
	if idx == nil || idx.st == nil || len(queryVec) == 0 {
		return nil, nil
	}
	recs, err := idx.st.ListMemoryEmbeddingsByModel(ctx, modelKey, candidateIDs)
	if err != nil {
		return nil, err
	}
	type pair struct {
		id  string
		sim float64
	}
	scored := make([]pair, 0, len(recs))
	for _, r := range recs {
		sim := cosineSimilarity(queryVec, r.Vector)
		if sim > 0 {
			scored = append(scored, pair{id: r.MemoryID, sim: sim})
		}
	}
	sort.Slice(scored, func(i, j int) bool { return scored[i].sim > scored[j].sim })
	if topK > 0 && len(scored) > topK {
		scored = scored[:topK]
	}
	out := make(map[string]float64, len(scored))
	for _, p := range scored {
		out[p.id] = p.sim
	}
	return out, nil
}

func cosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// HybridRetriever blends SQLite FTS5 lexical scores with optional semantic vector similarity and vitality.
// When Embedder or VectorIndex is nil, it transparently delegates to FTSRetriever with zero overhead.
type HybridRetriever struct {
	fts      *FTSRetriever
	st       *store.Store
	embedder Embedder
	vectors  VectorIndex
	cfg      VitalityConfig
	now      func() time.Time
}

func NewHybridRetriever(st *store.Store, cfg VitalityConfig, embedder Embedder, vectors VectorIndex) *HybridRetriever {
	if vectors == nil && st != nil {
		vectors = NewSQLiteVectorIndex(st)
	}
	return &HybridRetriever{
		fts:      NewFTSRetriever(st, cfg),
		st:       st,
		embedder: embedder,
		vectors:  vectors,
		cfg:      cfg,
		now:      time.Now,
	}
}

func contentDigest(m store.MemoryRecord) string {
	sum := sha256.Sum256([]byte(m.Category + "\n" + m.Title + "\n" + m.Content))
	return hex.EncodeToString(sum[:16])
}

func (h *HybridRetriever) Index(ctx context.Context, rec store.MemoryRecord) error {
	if h.embedder == nil || h.vectors == nil {
		return nil
	}
	if rec.Status == store.MemoryStatusDeleted {
		return h.vectors.Delete(ctx, rec.ID)
	}
	vecs, err := h.embedder.Embed(ctx, []string{rec.Title + "\n" + rec.Content})
	if err != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
		return err
	}
	return h.vectors.Upsert(ctx, rec.ID, h.embedder.ModelKey(), contentDigest(rec), vecs[0])
}

func (h *HybridRetriever) Remove(ctx context.Context, memoryID string) error {
	if h.vectors == nil {
		return nil
	}
	return h.vectors.Delete(ctx, memoryID)
}

func (h *HybridRetriever) Search(ctx context.Context, opts QueryOptions) ([]ScoredMemory, error) {
	if h.embedder == nil || h.vectors == nil || strings.TrimSpace(opts.Query) == "" {
		return h.fts.Search(ctx, opts)
	}
	limit := opts.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}

	// 1. Gather lexical candidates.
	lexOpts := opts
	lexOpts.Limit = max(limit*3, 30)
	lexHits, err := h.fts.Search(ctx, lexOpts)
	if err != nil {
		return nil, err
	}

	// 2. Embed query and score vectors over scoped records.
	qVecs, err := h.embedder.Embed(ctx, []string{opts.Query})
	if err != nil || len(qVecs) == 0 || len(qVecs[0]) == 0 {
		if len(lexHits) > limit {
			lexHits = lexHits[:limit]
		}
		return lexHits, nil
	}

	statuses := []string{store.MemoryStatusActive}
	if opts.IncludeDormant {
		statuses = append(statuses, store.MemoryStatusDormant)
	}
	if opts.IncludeArchived {
		statuses = append(statuses, store.MemoryStatusArchived, store.MemoryStatusSuperseded)
	}
	scoped, err := h.st.ListMemoriesFiltered(ctx, store.MemoryListFilter{
		WorkspacePath: opts.WorkspacePath,
		ProjectKey:    opts.ProjectKey,
		Statuses:      statuses,
	})
	if err != nil {
		return lexHits, nil
	}
	byID := make(map[string]store.MemoryRecord, len(scoped))
	candidateIDs := make([]string, 0, len(scoped))
	for _, m := range scoped {
		byID[m.ID] = m
		candidateIDs = append(candidateIDs, m.ID)
	}
	semScores, err := h.vectors.Search(ctx, h.embedder.ModelKey(), qVecs[0], candidateIDs, max(limit*3, 30))
	if err != nil {
		return lexHits, nil
	}

	// 3. Merge lexical + semantic + vitality.
	merged := make(map[string]ScoredMemory, len(lexHits)+len(semScores))
	for _, lh := range lexHits {
		merged[lh.Record.ID] = lh
	}
	now := h.now()
	for id, sem := range semScores {
		cur, exists := merged[id]
		if !exists {
			rec, ok := byID[id]
			if !ok {
				continue
			}
			cur = ScoredMemory{
				Record:   rec,
				Vitality: ComputeVitality(rec, now, h.cfg),
			}
		}
		cur.Semantic = sem
		merged[id] = cur
	}

	out := make([]ScoredMemory, 0, len(merged))
	for _, item := range merged {
		statusFactor := 1.0
		if item.Record.Status == store.MemoryStatusDormant {
			statusFactor = 0.88
		} else if item.Record.Status == store.MemoryStatusArchived || item.Record.Status == store.MemoryStatusSuperseded {
			statusFactor = 0.65
		}
		item.Score = (0.45*item.Lexical + 0.40*item.Semantic + 0.15*item.Vitality) * statusFactor
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if math.Abs(out[i].Score-out[j].Score) > 1e-6 {
			return out[i].Score > out[j].Score
		}
		return out[i].Record.UpdatedAt > out[j].Record.UpdatedAt
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
