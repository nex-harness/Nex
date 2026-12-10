package workspacesync

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsSensitivePathCrossPlatform(t *testing.T) {
	positives := []string{
		".env",
		".env.production",
		"config/.env.local",
		"certs/server.pem",
		"secrets\\private.key",
		"ios/App.mobileprovision",
		"keys/cert.p12",
		".npmrc",
	}
	for _, p := range positives {
		if !IsSensitivePath(p) {
			t.Fatalf("expected IsSensitivePath(%q) == true", p)
		}
	}
	negatives := []string{"main.go", "clients/web/src/App.tsx", "env.example", "README.md"}
	for _, p := range negatives {
		if IsSensitivePath(p) {
			t.Fatalf("expected IsSensitivePath(%q) == false", p)
		}
	}
}

func TestZeroPollutionSnapshotDeltaSlotPoolAndPatch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}
	ctx := context.Background()

	// 1. Setup source repo with 1 committed file + dirty tracked change + dirty untracked file + tracked secret .env + untracked .key!
	srcRepo := t.TempDir()
	_, _ = runGit(ctx, srcRepo, nil, "init", "-q")
	_ = os.WriteFile(filepath.Join(srcRepo, "app.go"), []byte("package main\nvar v = 1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcRepo, ".env"), []byte("API_SECRET=do_not_sync"), 0o644)
	_, _ = runGit(ctx, srcRepo, nil, "add", "app.go", ".env")
	_, _ = runGit(ctx, srcRepo, nil, "commit", "-m", "initial commit")

	headBefore, _ := runGit(ctx, srcRepo, nil, "rev-parse", "HEAD")

	// Dirty tracked modification + staged file + untracked file + untracked key
	_ = os.WriteFile(filepath.Join(srcRepo, "app.go"), []byte("package main\nvar v = 2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcRepo, "staged.go"), []byte("package main\nvar s = true\n"), 0o644)
	_, _ = runGit(ctx, srcRepo, nil, "add", "staged.go")
	_ = os.WriteFile(filepath.Join(srcRepo, "untracked.go"), []byte("package main\nvar u = 42\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcRepo, "prod.key"), []byte("PRIVATE KEY"), 0o600)

	statusBefore, _ := runGit(ctx, srcRepo, nil, "status", "--porcelain")

	snap1, err := CreateSnapshotCommit(ctx, srcRepo)
	if err != nil {
		t.Fatalf("CreateSnapshotCommit failed: %v", err)
	}
	headAfter, _ := runGit(ctx, srcRepo, nil, "rev-parse", "HEAD")
	statusAfter, _ := runGit(ctx, srcRepo, nil, "status", "--porcelain")
	if strings.TrimSpace(headBefore) != strings.TrimSpace(headAfter) {
		t.Fatalf("CreateSnapshotCommit mutated HEAD: %s vs %s", headBefore, headAfter)
	}
	if statusBefore != statusAfter {
		t.Fatalf("CreateSnapshotCommit mutated working tree status:\nbefore:\n%s\nafter:\n%s", statusBefore, statusAfter)
	}

	// 2. Full bundle checkout into persistent slot
	pool := NewSlotPool(t.TempDir(), 2)
	repoHash := RepoHash(srcRepo, "https://github.com/nex/test.git")
	bundle1 := filepath.Join(t.TempDir(), "full.bundle")
	ref1, base1, err := CreateBundle(ctx, srcRepo, snap1, nil, bundle1)
	if err != nil || base1 != "" {
		t.Fatalf("expected full bundle with empty base, got base=%q err=%v", base1, err)
	}

	slotDir, rel1, err := pool.Acquire(repoHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.CheckoutGitBundle(ctx, slotDir, bundle1, snap1, ref1, true); err != nil {
		t.Fatalf("CheckoutGitBundle failed: %v", err)
	}

	// Verify synced code present and secrets ABSENT (even tracked .env!)
	if raw, err := os.ReadFile(filepath.Join(slotDir, "untracked.go")); err != nil || !strings.Contains(string(raw), "42") {
		t.Fatalf("expected untracked.go synced in slot, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(slotDir, ".env")); !os.IsNotExist(err) {
		t.Fatalf("expected tracked .env stripped from slot checkout")
	}
	if _, err := os.Stat(filepath.Join(slotDir, "prod.key")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked prod.key stripped from slot checkout")
	}

	// Create dependency cache & custom .nex-sync-keep file inside slot, plus a stale untracked source file
	_ = os.MkdirAll(filepath.Join(slotDir, "node_modules", "pkg"), 0o755)
	_ = os.WriteFile(filepath.Join(slotDir, "node_modules", "pkg", "index.js"), []byte("module.exports=1"), 0o644)
	_ = os.WriteFile(filepath.Join(slotDir, "stale_tmp.go"), []byte("package main"), 0o644)
	_ = os.MkdirAll(filepath.Join(slotDir, "custom_cache"), 0o755)
	_ = os.WriteFile(filepath.Join(slotDir, "custom_cache", "warm.bin"), []byte("cache"), 0o644)
	rel1()

	// 3. Probe slot heads, modify source repo (add .nex-sync-keep), create delta bundle!
	heads := pool.ProbeSlotHeads(ctx, repoHash)
	if len(heads) != 1 || heads[0] != snap1 {
		t.Fatalf("expected ProbeSlotHeads [%s], got %+v", snap1, heads)
	}
	_ = os.WriteFile(filepath.Join(srcRepo, "app.go"), []byte("package main\nvar v = 3\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcRepo, ".nex-sync-keep"), []byte("custom_cache/\n"), 0o644)
	snap2, err := CreateSnapshotCommit(ctx, srcRepo)
	if err != nil {
		t.Fatal(err)
	}
	bundle2 := filepath.Join(t.TempDir(), "delta.bundle")
	ref2, base2, err := CreateBundle(ctx, srcRepo, snap2, heads, bundle2)
	if err != nil {
		t.Fatalf("delta CreateBundle failed: %v", err)
	}
	if base2 == "" {
		t.Fatalf("expected non-empty merge-base on delta bundle")
	}

	slotDir2, rel2, err := pool.Acquire(repoHash)
	if err != nil || slotDir2 != slotDir {
		t.Fatalf("expected reuse of slot-0 (%s), got %s (err=%v)", slotDir, slotDir2, err)
	}
	if err := pool.CheckoutGitBundle(ctx, slotDir2, bundle2, snap2, ref2, true); err != nil {
		t.Fatalf("delta CheckoutGitBundle failed: %v", err)
	}

	// Verify caches preserved AND stale_tmp.go cleaned!
	if _, err := os.Stat(filepath.Join(slotDir2, "node_modules", "pkg", "index.js")); err != nil {
		t.Fatalf("expected node_modules preserved across delta sync: %v", err)
	}
	if _, err := os.Stat(filepath.Join(slotDir2, "custom_cache", "warm.bin")); err != nil {
		t.Fatalf("expected .nex-sync-keep cache preserved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(slotDir2, "stale_tmp.go")); !os.IsNotExist(err) {
		t.Fatalf("expected stale untracked source file cleaned")
	}

	// 4. Simulate remote worker modifying app.go and adding fix.go -> GeneratePatch
	_ = os.WriteFile(filepath.Join(slotDir2, "app.go"), []byte("package main\nvar v = 99\n"), 0o644)
	_ = os.WriteFile(filepath.Join(slotDir2, "fix.go"), []byte("package main\nfunc fix() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(slotDir2, ".env.leak"), []byte("NO=1"), 0o644)

	diff, fc, add, del, err := GeneratePatch(ctx, slotDir2, snap2)
	if err != nil {
		t.Fatalf("GeneratePatch failed: %v", err)
	}
	if fc != 2 || add < 2 || del < 1 || !strings.Contains(diff, "v = 99") || strings.Contains(diff, ".env.leak") {
		t.Fatalf("unexpected patch output: fc=%d add=%d del=%d diff=%q", fc, add, del, diff)
	}
	rel2()

	// 5. ClearAll reclaims slots
	removedSlots, removedBytes, err := pool.ClearAll()
	if err != nil || removedSlots != 1 || removedBytes <= 0 {
		t.Fatalf("unexpected ClearAll result: slots=%d bytes=%d err=%v", removedSlots, removedBytes, err)
	}
}

func TestFilesCASPackAndExtract(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, "src"), 0o755)
	_ = os.MkdirAll(filepath.Join(src, "node_modules", "foo"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "src", "main.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(src, ".env"), []byte("SECRET=1"), 0o600)
	_ = os.WriteFile(filepath.Join(src, "node_modules", "foo", "a.js"), []byte("x"), 0o644)

	arch := filepath.Join(t.TempDir(), "cas.tar.gz")
	if err := PackFilesArchive(ctx, src, arch, 10<<20); err != nil {
		t.Fatal(err)
	}

	dest := t.TempDir()
	if err := ExtractFilesArchive(ctx, arch, dest, true); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(dest, "src", "main.txt")); err != nil || string(raw) != "hello" {
		t.Fatalf("expected main.txt extracted, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, ".env")); !os.IsNotExist(err) {
		t.Fatal("expected .env excluded from files_cas archive")
	}
	if _, err := os.Stat(filepath.Join(dest, "node_modules")); !os.IsNotExist(err) {
		t.Fatal("expected node_modules excluded from files_cas archive")
	}
}
