package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResolveProjectKeyGitAndWorktree(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo-a")
	sub := filepath.Join(repo, "clients", "web")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCfg := `[remote "origin"]
	url = git@github.com:Nex-Harness/Nex.git
`
	if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte(gitCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	// Second checkout on a completely different path using HTTPS remote URL
	repo2 := filepath.Join(tmp, "other-machine", "checkout")
	if err := os.MkdirAll(filepath.Join(repo2, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitCfg2 := `[remote "origin"]
	url = https://github.com/nex-harness/nex
`
	if err := os.WriteFile(filepath.Join(repo2, ".git", "config"), []byte(gitCfg2), 0o644); err != nil {
		t.Fatal(err)
	}

	// Worktree pointing via .git file + commondir
	wtDir := filepath.Join(tmp, "repo-wt")
	wtGitDir := filepath.Join(repo, ".git", "worktrees", "repo-wt")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644)

	k1 := ResolveProjectKey(repo)
	kSub := ResolveProjectKey(sub)
	k2 := ResolveProjectKey(repo2)
	kWT := ResolveProjectKey(wtDir)

	const want = "git:github.com/nex-harness/nex"
	if k1 != want || kSub != want || k2 != want || kWT != want {
		t.Fatalf("expected all checkouts/subdirs/worktrees to resolve to %q, got k1=%q kSub=%q k2=%q kWT=%q", want, k1, kSub, k2, kWT)
	}
}

func TestMemoriesFTSMultiTermAndCJK(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, err = st.UpsertMemory(ctx, MemoryRecord{
		ID:       "mem_go_cgo",
		Scope:    "global",
		Category: "preference",
		Title:    "Go static binary build",
		Content:  "Always build pure Go server with CGO_ENABLED=0 before release.",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.UpsertMemory(ctx, MemoryRecord{
		ID:       "mem_zh_ui",
		Scope:    "global",
		Category: "convention",
		Title:    "前端国际化规范",
		Content:  "所有用户可见文案必须同时写入 en-US 和 zh-CN 词典，禁止硬编码语言判断。",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Multi-term non-contiguous English query ("go cgo")
	hits, err := st.SearchMemories(ctx, "", "go cgo", 10)
	if err != nil {
		t.Fatalf("SearchMemories failed: %v", err)
	}
	if len(hits) == 0 || hits[0].ID != "mem_go_cgo" {
		t.Fatalf("expected mem_go_cgo for multi-term query 'go cgo', got %+v", hits)
	}

	// Multi-term Chinese query
	zhHits, err := st.SearchMemories(ctx, "", "国际化 词典", 10)
	if err != nil {
		t.Fatalf("Chinese SearchMemories failed: %v", err)
	}
	if len(zhHits) == 0 || zhHits[0].ID != "mem_zh_ui" {
		t.Fatalf("expected mem_zh_ui for Chinese query, got %+v", zhHits)
	}
}

func TestMemoryLifecycleReheatDeltaSyncAndProjectIsolation(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Project memory with empty workspace_path must NOT leak into other projects.
	_, err = st.UpsertMemory(ctx, MemoryRecord{
		ID:            "mem_proj_a",
		Scope:         "project",
		WorkspacePath: "/tmp/proj-a",
		Category:      "fact",
		Title:         "Proj A fact",
		Content:       "Uses port 9001",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.UpsertMemory(ctx, MemoryRecord{
		ID:       "mem_proj_empty",
		Scope:    "project",
		Category: "fact",
		Title:    "Unbound project",
		Content:  "Should not leak to proj-b",
	})
	if err != nil {
		t.Fatal(err)
	}
	listB, err := st.ListMemories(ctx, "/tmp/proj-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(listB) != 0 {
		t.Fatalf("expected 0 memories for unrelated /tmp/proj-b, got %+v", listB)
	}

	// Dormant memory reheats on explicit hit.
	_, ok, err := st.UpdateMemoryLifecycleStatus(ctx, "mem_proj_a", MemoryStatusDormant, "low_utility", 0, time.Now().UnixMilli())
	if err != nil || !ok {
		t.Fatalf("failed to mark dormant: ok=%v err=%v", ok, err)
	}
	m, reheated, err := st.RecordMemoryHit(ctx, "mem_proj_a", time.Now().UnixMilli())
	if err != nil || !reheated || m == nil || m.Status != MemoryStatusActive || m.HitCount != 1 {
		t.Fatalf("expected dormant memory to reheat on hit, got m=%+v reheated=%v err=%v", m, reheated, err)
	}

	// Delta sync applies newer revision & skips stale revision.
	st2, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	delta, err := st.ListMemoriesSinceRevision(ctx, 0)
	if err != nil || len(delta) < 2 {
		t.Fatalf("expected delta >= 2 records, got %d err=%v", len(delta), err)
	}
	applied, err := st2.ApplyMemoryDelta(ctx, delta)
	if err != nil || applied != len(delta) {
		t.Fatalf("ApplyMemoryDelta applied=%d want=%d err=%v", applied, len(delta), err)
	}
	// Applying older revision must be ignored.
	stale := *m
	stale.Revision = 1
	stale.Title = "Stale overwrite"
	applied2, err := st2.ApplyMemoryDelta(ctx, []MemoryRecord{stale})
	if err != nil || applied2 != 0 {
		t.Fatalf("expected stale delta to be ignored, applied=%d err=%v", applied2, err)
	}
	got, err := st2.GetMemory(ctx, "mem_proj_a")
	if err != nil || got.Title != "Proj A fact" {
		t.Fatalf("stale delta corrupted record: %+v", got)
	}
}
