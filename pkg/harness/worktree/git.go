package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var nonSlugCharsRe = regexp.MustCompile(`[^a-z0-9._-]+`)

func defaultBaseDir(dataDir string) string {
	d := strings.TrimSpace(dataDir)
	if d != "" {
		return filepath.Join(d, "worktrees")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(strings.TrimSpace(home), ".nex", "worktrees")
	}
	return filepath.Join(os.TempDir(), "nex-worktrees")
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

func runGitWithInput(ctx context.Context, dir string, stdin []byte, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

// ResolveRepoRoot resolves any directory inside a Git repository or one of its worktrees
// back to the canonical main repository root path.
func ResolveRepoRoot(ctx context.Context, dir string) (string, error) {
	d := strings.TrimSpace(dir)
	if d == "" {
		return "", errors.New("repository path is required")
	}
	abs, err := filepath.Abs(d)
	if err != nil {
		return "", err
	}
	if info, statErr := os.Stat(abs); statErr != nil || !info.IsDir() {
		return "", fmt.Errorf("directory does not exist: %s", abs)
	}
	// Resolve symlinks where possible so macOS /var -> /private/var compares consistently.
	if real, rErr := filepath.EvalSymlinks(abs); rErr == nil {
		abs = real
	}

	commonDirRaw, err := runGit(ctx, abs, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("not a git repository: %s", abs)
	}
	commonDir := strings.TrimSpace(commonDirRaw)
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Clean(filepath.Join(abs, commonDir))
	}
	if realCommon, rErr := filepath.EvalSymlinks(commonDir); rErr == nil {
		commonDir = realCommon
	}

	// For a standard repo, commonDir ends in "/.git", so its parent is the main checkout root.
	if filepath.Base(commonDir) == ".git" {
		return filepath.Dir(commonDir), nil
	}
	// Bare repo or custom gitdir fallback: use --show-toplevel
	topRaw, topErr := runGit(ctx, abs, "rev-parse", "--show-toplevel")
	if topErr == nil && strings.TrimSpace(topRaw) != "" {
		top := strings.TrimSpace(topRaw)
		if realTop, rErr := filepath.EvalSymlinks(top); rErr == nil {
			top = realTop
		}
		return top, nil
	}
	return commonDir, nil
}

// SanitizeSlug normalizes a user or repo name into a safe path/branch token.
func SanitizeSlug(raw string, fallback string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, " ", "-")
	s = strings.ReplaceAll(s, "/", "-")
	s = strings.ReplaceAll(s, "\\", "-")
	s = nonSlugCharsRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-._")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-._")
	}
	if s == "" {
		return fallback
	}
	return s
}

// ExternalWorktreePath computes `<baseDir>/<repo-slug>-<hash8>/<wtID>`.
func ExternalWorktreePath(baseDir, repoRootPath, wtID string) string {
	norm := filepath.ToSlash(filepath.Clean(repoRootPath))
	sum := sha256.Sum256([]byte(norm))
	hash8 := hex.EncodeToString(sum[:4])
	repoSlug := SanitizeSlug(filepath.Base(repoRootPath), "repo")
	return filepath.Join(baseDir, fmt.Sprintf("%s-%s", repoSlug, hash8), wtID)
}

// ResolveBaseRef determines the starting ref and commit SHA according to explicit ref or mode.
func ResolveBaseRef(ctx context.Context, repoRoot, explicitRef, mode string) (baseRef string, baseCommit string, err error) {
	if ref := strings.TrimSpace(explicitRef); ref != "" {
		sha, vErr := runGit(ctx, repoRoot, "rev-parse", "--verify", ref+"^{commit}")
		if vErr != nil {
			return "", "", fmt.Errorf("base ref %q not found: %w", ref, vErr)
		}
		return ref, strings.TrimSpace(sha), nil
	}

	if mode == "remote_head" {
		if sym, sErr := runGit(ctx, repoRoot, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); sErr == nil {
			cand := strings.TrimSpace(sym)
			if cand != "" {
				if sha, vErr := runGit(ctx, repoRoot, "rev-parse", "--verify", cand+"^{commit}"); vErr == nil {
					return cand, strings.TrimSpace(sha), nil
				}
			}
		}
		for _, cand := range []string{"origin/main", "origin/master"} {
			if sha, vErr := runGit(ctx, repoRoot, "rev-parse", "--verify", cand+"^{commit}"); vErr == nil {
				return cand, strings.TrimSpace(sha), nil
			}
		}
	}

	// Fallback / local_head: current HEAD
	sha, err := runGit(ctx, repoRoot, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", "", fmt.Errorf("repository has no commits (HEAD unresolved): %w", err)
	}
	curBranch, bErr := runGit(ctx, repoRoot, "rev-parse", "--abbrev-ref", "HEAD")
	if bErr == nil {
		b := strings.TrimSpace(curBranch)
		if b != "" && b != "HEAD" {
			return b, strings.TrimSpace(sha), nil
		}
	}
	return "HEAD", strings.TrimSpace(sha), nil
}

// gitWorktreePorcelainEntry represents one block from `git worktree list --porcelain`.
type gitWorktreePorcelainEntry struct {
	Path       string
	Head       string
	Branch     string
	Detached   bool
	Bare       bool
	Prunable   bool
	Locked     bool
}

func listGitWorktreesPorcelain(ctx context.Context, repoRoot string) ([]gitWorktreePorcelainEntry, error) {
	raw, err := runGit(ctx, repoRoot, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var out []gitWorktreePorcelainEntry
	var cur *gitWorktreePorcelainEntry
	flush := func() {
		if cur != nil && cur.Path != "" {
			if real, rErr := filepath.EvalSymlinks(cur.Path); rErr == nil {
				cur.Path = real
			}
			out = append(out, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &gitWorktreePorcelainEntry{Path: strings.TrimSpace(strings.TrimPrefix(line, "worktree "))}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "detached":
			cur.Detached = true
		case line == "bare":
			cur.Bare = true
		case strings.HasPrefix(line, "prunable"):
			cur.Prunable = true
		case strings.HasPrefix(line, "locked"):
			cur.Locked = true
		}
	}
	flush()
	return out, nil
}

type worktreeGitStats struct {
	ChangedFiles int
	Additions    int
	Deletions    int
	AheadCount   int
	BehindCount  int
	Dirty        bool
	BranchName   string
	Detached     bool
}

func collectWorktreeStats(ctx context.Context, wtPath, baseRef, baseCommit string) worktreeGitStats {
	var st worktreeGitStats
	if info, err := os.Stat(wtPath); err != nil || !info.IsDir() {
		return st
	}
	if br, err := runGit(ctx, wtPath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		b := strings.TrimSpace(br)
		if b == "HEAD" {
			st.Detached = true
		} else {
			st.BranchName = b
		}
	}
	if porcelain, err := runGit(ctx, wtPath, "status", "--porcelain"); err == nil {
		lines := strings.Split(strings.TrimSpace(porcelain), "\n")
		for _, l := range lines {
			if strings.TrimSpace(l) != "" {
				st.ChangedFiles++
				st.Dirty = true
			}
		}
	}
	if numstat, err := runGit(ctx, wtPath, "diff", "--numstat", "HEAD"); err == nil {
		adds, dels := parseNumstatTotals(numstat)
		st.Additions += adds
		st.Deletions += dels
	}
	// Ahead / behind relative to baseRef (or baseCommit)
	compareRef := strings.TrimSpace(baseRef)
	if compareRef == "" {
		compareRef = strings.TrimSpace(baseCommit)
	}
	if compareRef != "" {
		if lr, err := runGit(ctx, wtPath, "rev-list", "--left-right", "--count", compareRef+"...HEAD"); err == nil {
			parts := strings.Fields(strings.TrimSpace(lr))
			if len(parts) == 2 {
				st.BehindCount, _ = strconv.Atoi(parts[0])
				st.AheadCount, _ = strconv.Atoi(parts[1])
			}
		}
	}
	return st
}

func parseNumstatTotals(numstat string) (adds, dels int) {
	for _, line := range strings.Split(strings.TrimSpace(numstat), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 3 {
			continue
		}
		if a, err := strconv.Atoi(fields[0]); err == nil {
			adds += a
		}
		if d, err := strconv.Atoi(fields[1]); err == nil {
			dels += d
		}
	}
	return adds, dels
}

func branchExists(ctx context.Context, repoRoot, branch string) bool {
	_, err := runGit(ctx, repoRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

func listRepoRefs(ctx context.Context, dir, defaultMode string) (*RepoRefsInfo, error) {
	repoRoot, err := ResolveRepoRoot(ctx, dir)
	if err != nil {
		return &RepoRefsInfo{IsGitRepo: false}, nil
	}
	info := &RepoRefsInfo{
		IsGitRepo:    true,
		RepoRootPath: repoRoot,
	}
	if cur, err := runGit(ctx, repoRoot, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		info.CurrentBranch = strings.TrimSpace(cur)
	}
	if sym, err := runGit(ctx, repoRoot, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		info.DefaultRemoteRef = strings.TrimSpace(sym)
	} else {
		for _, cand := range []string{"origin/main", "origin/master"} {
			if _, vErr := runGit(ctx, repoRoot, "rev-parse", "--verify", cand+"^{commit}"); vErr == nil {
				info.DefaultRemoteRef = cand
				break
			}
		}
	}
	if rec, _, err := ResolveBaseRef(ctx, repoRoot, "", defaultMode); err == nil {
		info.RecommendedBase = rec
	}
	if raw, err := runGit(ctx, repoRoot, "branch", "--format=%(refname:short)"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
			if b := strings.TrimSpace(line); b != "" {
				info.LocalBranches = append(info.LocalBranches, b)
			}
		}
	}
	if raw, err := runGit(ctx, repoRoot, "branch", "-r", "--format=%(refname:short)"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
			b := strings.TrimSpace(line)
			if b != "" && !strings.HasSuffix(b, "/HEAD") {
				info.RemoteBranches = append(info.RemoteBranches, b)
			}
		}
	}
	return info, nil
}
