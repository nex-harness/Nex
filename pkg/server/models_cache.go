package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
)

const (
	modelsDevCacheTTL      = 12 * time.Hour
	modelsDevFetchTimeout  = 20 * time.Second
	modelsDevLookupTimeout = 12 * time.Second
	modelsDevFailCooldown  = 3 * time.Minute
	modelsDevCacheFileName = "models_dev_cache.json"
)

type modelsDevCache struct {
	mu          sync.RWMutex
	catalog     []ai.ModelMeta
	fetchedAt   time.Time
	lastFailAt  time.Time
	diskLoaded  bool
	refreshMu   sync.Mutex
	refreshWait chan struct{}
}

func (s *Server) configuredModelsDevURL(ctx context.Context) string {
	if s.store == nil {
		return ""
	}
	prefs, err := s.store.GetUserPreferences(ctx)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(prefs.ModelsDevURL)
}

func (s *Server) modelsDevCachePath() string {
	if s.store == nil || s.store.DataDir() == "" {
		return ""
	}
	return filepath.Join(s.store.DataDir(), modelsDevCacheFileName)
}

func (s *Server) ensureDiskModelsCatalogLoaded() {
	s.modelsCache.mu.RLock()
	loaded := s.modelsCache.diskLoaded
	s.modelsCache.mu.RUnlock()
	if loaded {
		return
	}

	s.modelsCache.mu.Lock()
	defer s.modelsCache.mu.Unlock()
	if s.modelsCache.diskLoaded {
		return
	}
	s.modelsCache.diskLoaded = true

	p := s.modelsDevCachePath()
	if p == "" {
		return
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 {
		return
	}
	parsed, err := ai.ParseModelsDevJSON(raw)
	if err != nil || len(parsed) == 0 {
		return
	}
	s.modelsCache.catalog = parsed
	s.modelsCache.fetchedAt = info.ModTime()
}

func (s *Server) saveModelsCatalogToDisk(raw []byte) {
	p := s.modelsDevCachePath()
	if p == "" || len(raw) == 0 {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, p)
	}
}

func (s *Server) invalidateModelsCatalogCache() {
	s.modelsCache.mu.Lock()
	s.modelsCache.catalog = nil
	s.modelsCache.fetchedAt = time.Time{}
	s.modelsCache.lastFailAt = time.Time{}
	s.modelsCache.diskLoaded = false
	s.modelsCache.mu.Unlock()

	if p := s.modelsDevCachePath(); p != "" {
		_ = os.Remove(p)
	}
}

func (s *Server) refreshModelsCatalog(ctx context.Context, endpoint string, persist bool) ([]ai.ModelMeta, error) {
	isDefault := strings.TrimSpace(endpoint) == ""
	resolvedEndpoint := strings.TrimSpace(endpoint)
	if isDefault {
		resolvedEndpoint = s.configuredModelsDevURL(ctx)
	}

	// Coalesce concurrent default-endpoint fetches so parallel lookups only hit models.dev once.
	if isDefault {
		s.modelsCache.refreshMu.Lock()
		if ch := s.modelsCache.refreshWait; ch != nil {
			s.modelsCache.refreshMu.Unlock()
			select {
			case <-ch:
				s.modelsCache.mu.RLock()
				cat := s.modelsCache.catalog
				s.modelsCache.mu.RUnlock()
				if len(cat) > 0 {
					return cat, nil
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			s.modelsCache.refreshMu.Lock()
		}
		waitCh := make(chan struct{})
		s.modelsCache.refreshWait = waitCh
		s.modelsCache.refreshMu.Unlock()
		defer func() {
			s.modelsCache.refreshMu.Lock()
			s.modelsCache.refreshWait = nil
			close(waitCh)
			s.modelsCache.refreshMu.Unlock()
		}()
	}

	fetchCtx, cancel := context.WithTimeout(ctx, modelsDevFetchTimeout)
	defer cancel()

	raw, err := ai.FetchModelsDevRaw(fetchCtx, s.client, resolvedEndpoint)
	if err != nil {
		if isDefault {
			s.modelsCache.mu.Lock()
			s.modelsCache.lastFailAt = time.Now()
			s.modelsCache.mu.Unlock()
		}
		return nil, err
	}
	parsed, err := ai.ParseModelsDevJSON(raw)
	if err != nil {
		if isDefault {
			s.modelsCache.mu.Lock()
			s.modelsCache.lastFailAt = time.Now()
			s.modelsCache.mu.Unlock()
		}
		return nil, err
	}

	if len(parsed) > 0 {
		s.modelsCache.mu.Lock()
		s.modelsCache.catalog = parsed
		s.modelsCache.fetchedAt = time.Now()
		s.modelsCache.lastFailAt = time.Time{}
		s.modelsCache.diskLoaded = true
		s.modelsCache.mu.Unlock()
		if persist {
			s.saveModelsCatalogToDisk(raw)
		}
		if updated, bErr := s.backfillExistingModelPricingAndCompact(ctx, parsed); bErr == nil && updated > 0 {
			s.BroadcastConfigSync(ctx)
		}
	}
	return parsed, nil
}

// localModelsDevCatalog returns the cached disk/memory catalog or the embedded seed without network I/O.
func (s *Server) localModelsDevCatalog() []ai.ModelMeta {
	s.ensureDiskModelsCatalogLoaded()
	s.modelsCache.mu.RLock()
	cat := s.modelsCache.catalog
	s.modelsCache.mu.RUnlock()
	if len(cat) > 0 {
		return cat
	}
	seed, _ := ai.EmbeddedModelsCatalog()
	return seed
}

// backfillExistingModelPricingAndCompact upgrades already-configured models in SQLite
// by filling missing tiered pricing metadata and applying the tier-aware default
// auto-compact threshold ONLY when the model is still using the unset default (0).
// Explicit user values (including an explicit 80%) are never overwritten.
func (s *Server) backfillExistingModelPricingAndCompact(ctx context.Context, catalog []ai.ModelMeta) (int, error) {
	if s.store == nil || len(catalog) == 0 {
		return 0, nil
	}
	existing, err := s.store.ListModels(ctx, "")
	if err != nil || len(existing) == 0 {
		return 0, err
	}
	var updates []ai.ModelMeta
	for _, m := range existing {
		meta, ok := ai.LookupModelMetaForProvider(catalog, m.ID, m.ProviderID)
		if !ok {
			continue
		}
		changed := false
		if len(m.Pricing.Tiers) == 0 && len(meta.Pricing.Tiers) > 0 {
			if m.Pricing.InputPer1M == 0 && m.Pricing.OutputPer1M == 0 &&
				(meta.Pricing.InputPer1M > 0 || meta.Pricing.OutputPer1M > 0) {
				m.Pricing = meta.Pricing
			} else {
				m.Pricing.Tiers = meta.Pricing.Tiers
			}
			changed = true
		}
		if m.AutoCompactThresholdPct == 0 {
			if rec := ai.RecommendedAutoCompactThresholdPct(m.ContextWindow, m.Pricing); rec > 0 {
				m.AutoCompactThresholdPct = rec
				changed = true
			}
		}
		if changed {
			updates = append(updates, m)
		}
	}
	if len(updates) == 0 {
		return 0, nil
	}
	if err := s.store.UpsertModelsBatch(ctx, updates, true); err != nil {
		return 0, err
	}
	return len(updates), nil
}

// getModelsDevCatalog returns the cached models.dev catalog (memory -> disk -> live fetch -> embedded seed).
// When the cached catalog is older than modelsDevCacheTTL, it returns the cached snapshot immediately
// and triggers a non-blocking background refresh.
func (s *Server) getModelsDevCatalog(ctx context.Context) []ai.ModelMeta {
	s.ensureDiskModelsCatalogLoaded()

	s.modelsCache.mu.RLock()
	cat := s.modelsCache.catalog
	fetchedAt := s.modelsCache.fetchedAt
	lastFailAt := s.modelsCache.lastFailAt
	s.modelsCache.mu.RUnlock()

	if len(cat) > 0 {
		if time.Since(fetchedAt) > modelsDevCacheTTL && time.Since(lastFailAt) > modelsDevFailCooldown {
			go func() {
				bgCtx, cancel := context.WithTimeout(context.Background(), modelsDevFetchTimeout)
				defer cancel()
				_, _ = s.refreshModelsCatalog(bgCtx, "", true)
			}()
		}
		return cat
	}

	// Avoid blocking every lookup for 5-20s when upstream is unreachable; respect cooldown and serve embedded seed.
	if !lastFailAt.IsZero() && time.Since(lastFailAt) <= modelsDevFailCooldown {
		seed, _ := ai.EmbeddedModelsCatalog()
		return seed
	}

	lookupCtx, cancel := context.WithTimeout(ctx, modelsDevLookupTimeout)
	defer cancel()
	if live, err := s.refreshModelsCatalog(lookupCtx, "", true); err == nil && len(live) > 0 {
		return live
	}

	seed, _ := ai.EmbeddedModelsCatalog()
	return seed
}
