package workspacesync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const DefaultMaxSlotsPerRepo = 3

// SlotPool manages isolated persistent build directories under <baseDir>/<repoHash>/slot-<N>
// using an in-process mutex so concurrent builds never corrupt shared dependency caches.
type SlotPool struct {
	baseDir  string
	maxSlots int

	mu    sync.Mutex
	inUse map[string]bool
}

// NewSlotPool constructs a persistent build slot pool rooted at baseDir.
func NewSlotPool(baseDir string, maxSlots int) *SlotPool {
	if maxSlots <= 0 {
		maxSlots = DefaultMaxSlotsPerRepo
	}
	_ = os.MkdirAll(baseDir, 0o755)
	return &SlotPool{
		baseDir:  baseDir,
		maxSlots: maxSlots,
		inUse:    make(map[string]bool),
	}
}

// ProbeSlotHeads returns unique HEAD commit SHAs currently checked out across slots for repoHash.
func (p *SlotPool) ProbeSlotHeads(ctx context.Context, repoHash string) []string {
	if p == nil || strings.TrimSpace(repoHash) == "" {
		return nil
	}
	repoDir := filepath.Join(p.baseDir, repoHash)
	entries, err := os.ReadDir(repoDir)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var heads []string
	for _, ent := range entries {
		if !ent.IsDir() || !strings.HasPrefix(ent.Name(), "slot-") {
			continue
		}
		slotDir := filepath.Join(repoDir, ent.Name())
		if _, err := os.Stat(filepath.Join(slotDir, ".git")); err != nil {
			continue
		}
		out, err := runGit(ctx, slotDir, nil, "rev-parse", "--verify", "HEAD")
		if err != nil {
			continue
		}
		sha := strings.TrimSpace(out)
		if sha != "" && !seen[sha] {
			seen[sha] = true
			heads = append(heads, sha)
		}
	}
	sort.Strings(heads)
	return heads
}

// Acquire claims an idle persistent slot for repoHash (preferring existing slots first) and returns
// its directory path together with a release callback.
func (p *SlotPool) Acquire(repoHash string) (slotDir string, release func(), err error) {
	if strings.TrimSpace(repoHash) == "" {
		repoHash = "default"
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	repoDir := filepath.Join(p.baseDir, repoHash)
	_ = os.MkdirAll(repoDir, 0o755)

	// Prefer reusing an existing idle slot (e.g. slot-0) so warm build/dependency caches hit first.
	for i := 0; i < p.maxSlots; i++ {
		candidate := filepath.Join(repoDir, fmt.Sprintf("slot-%d", i))
		if p.inUse[candidate] {
			continue
		}
		if _, statErr := os.Stat(candidate); statErr == nil {
			p.inUse[candidate] = true
			return candidate, p.makeReleaser(candidate), nil
		}
	}

	// Allocate first free index up to maxSlots.
	for i := 0; i < p.maxSlots; i++ {
		candidate := filepath.Join(repoDir, fmt.Sprintf("slot-%d", i))
		if p.inUse[candidate] {
			continue
		}
		if err := os.MkdirAll(candidate, 0o755); err != nil {
			return "", nil, err
		}
		p.inUse[candidate] = true
		return candidate, p.makeReleaser(candidate), nil
	}

	return "", nil, fmt.Errorf("all %d build slots for repo %s are currently busy", p.maxSlots, repoHash)
}

func (p *SlotPool) makeReleaser(slotDir string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			delete(p.inUse, slotDir)
			p.mu.Unlock()
		})
	}
}

// CheckoutGitBundle fetches refName (or commitSHA) from bundlePath into slotDir, resets HEAD cleanly,
// and cleans untracked source files while preserving dependency & build cache directories when preserveCache is true.
func (p *SlotPool) CheckoutGitBundle(ctx context.Context, slotDir, bundlePath, commitSHA, refName string, preserveCache bool) error {
	if _, err := os.Stat(filepath.Join(slotDir, ".git")); err != nil {
		if _, err := runGit(ctx, slotDir, nil, "init", "-q"); err != nil {
			return err
		}
	}
	fetchTarget := strings.TrimSpace(refName)
	if fetchTarget == "" {
		fetchTarget = "HEAD"
	}
	if _, err := runGit(ctx, slotDir, nil, "fetch", "--force", bundlePath, fetchTarget); err != nil {
		return err
	}
	checkoutRef := "FETCH_HEAD"
	if commitSHA != "" {
		if _, err := runGit(ctx, slotDir, nil, "cat-file", "-e", commitSHA+"^{commit}"); err == nil {
			checkoutRef = commitSHA
		}
	}
	if _, err := runGit(ctx, slotDir, nil, "checkout", "--detach", "--force", checkoutRef); err != nil {
		return err
	}
	if _, err := runGit(ctx, slotDir, nil, "reset", "--hard", checkoutRef); err != nil {
		return err
	}

	if !preserveCache {
		_, err := runGit(ctx, slotDir, nil, "clean", "-fdx")
		return err
	}

	cleanArgs := []string{"clean", "-fd"}
	for _, d := range defaultProtectedCacheDirs {
		cleanArgs = append(cleanArgs, "-e", d+"/")
	}
	if keepRaw, err := os.ReadFile(filepath.Join(slotDir, ".nex-sync-keep")); err == nil {
		for _, line := range strings.Split(string(keepRaw), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			cleanArgs = append(cleanArgs, "-e", trimmed)
		}
	}
	_, err := runGit(ctx, slotDir, nil, cleanArgs...)
	return err
}

// ClearAll removes all non-busy slot directories under baseDir and returns reclaimed count and byte total.
func (p *SlotPool) ClearAll() (removedSlots int, removedBytes int64, err error) {
	if p == nil {
		return 0, 0, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	repoEntries, err := os.ReadDir(p.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	for _, repoEnt := range repoEntries {
		if !repoEnt.IsDir() {
			continue
		}
		repoPath := filepath.Join(p.baseDir, repoEnt.Name())
		slots, sErr := os.ReadDir(repoPath)
		if sErr != nil {
			continue
		}
		for _, slotEnt := range slots {
			if !slotEnt.IsDir() {
				continue
			}
			slotPath := filepath.Join(repoPath, slotEnt.Name())
			if p.inUse[slotPath] {
				continue
			}
			sz := dirSizeBytes(slotPath)
			if rmErr := os.RemoveAll(slotPath); rmErr == nil {
				removedSlots++
				removedBytes += sz
			}
		}
		// Remove empty repo parent folder.
		if rem, rErr := os.ReadDir(repoPath); rErr == nil && len(rem) == 0 {
			_ = os.Remove(repoPath)
		}
	}
	return removedSlots, removedBytes, nil
}

func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
