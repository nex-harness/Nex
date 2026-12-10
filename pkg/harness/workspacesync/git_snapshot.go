package workspacesync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

const (
	MaxDiffPreviewBytes = 8192
	SnapshotRefPrefix   = "refs/nex-snap/"
)

// RepoHash returns a deterministic 16-hex identifier derived from normalized git remote URL or workDir path.
func RepoHash(workDir, remoteURL string) string {
	key := normalizeRemote(remoteURL)
	if key == "" {
		abs, err := filepath.Abs(workDir)
		if err != nil {
			abs = filepath.Clean(workDir)
		}
		key = filepath.ToSlash(abs)
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

func normalizeRemote(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimSuffix(s, "/")
	s = strings.TrimSuffix(s, ".git")
	if !strings.Contains(s, "://") {
		if at := strings.Index(s, "@"); at >= 0 {
			s = s[at+1:]
		}
		if colon := strings.Index(s, ":"); colon > 0 && !strings.Contains(s[:colon], "/") {
			s = s[:colon] + "/" + strings.TrimPrefix(s[colon+1:], "/")
		}
		return strings.ToLower(strings.TrimPrefix(s, "/"))
	}
	u, err := url.Parse(s)
	if err != nil {
		return strings.ToLower(s)
	}
	u.User = nil
	host := strings.ToLower(u.Hostname())
	p := strings.TrimPrefix(strings.TrimSuffix(u.Path, ".git"), "/")
	if host == "" {
		return strings.ToLower(p)
	}
	return host + "/" + strings.ToLower(p)
}

func runGit(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	env := append(os.Environ(),
		"GIT_AUTHOR_NAME=Nex Teamwork",
		"GIT_AUTHOR_EMAIL=teamwork@nex.local",
		"GIT_COMMITTER_NAME=Nex Teamwork",
		"GIT_COMMITTER_EMAIL=teamwork@nex.local",
	)
	env = append(env, extraEnv...)
	cmd.Env = env
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(errBuf.String())
		if errMsg == "" {
			errMsg = err.Error()
		}
		return out.String(), fmt.Errorf("git %s: %s", strings.Join(args, " "), errMsg)
	}
	return out.String(), nil
}

func prepareTempGitIndex(repoDir string) (idxPath string, cleanup func(), err error) {
	tmpDir, err := os.MkdirTemp("", "nex-git-idx-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup = func() { _ = os.RemoveAll(tmpDir) }
	idxPath = filepath.Join(tmpDir, "index")

	origIdx := filepath.Join(repoDir, ".git", "index")
	if raw, err := os.ReadFile(origIdx); err == nil {
		if wErr := os.WriteFile(idxPath, raw, 0o600); wErr != nil {
			cleanup()
			return "", func() {}, wErr
		}
	}
	return idxPath, cleanup, nil
}

func stripSensitiveFromIndex(ctx context.Context, repoDir string, idxEnv []string) error {
	raw, err := runGit(ctx, repoDir, idxEnv, "ls-files", "--cached", "-z")
	if err != nil {
		return err
	}
	if raw == "" {
		return nil
	}
	var toRemove []string
	for _, entry := range strings.Split(raw, "\x00") {
		if entry == "" {
			continue
		}
		if IsSensitivePath(entry) {
			toRemove = append(toRemove, entry)
		}
	}
	if len(toRemove) == 0 {
		return nil
	}
	// Remove in batches to stay well below OS arg length limits.
	const batchSize = 64
	for i := 0; i < len(toRemove); i += batchSize {
		end := i + batchSize
		if end > len(toRemove) {
			end = len(toRemove)
		}
		args := append([]string{"rm", "--cached", "-q", "--ignore-unmatch", "--"}, toRemove[i:end]...)
		if _, err := runGit(ctx, repoDir, idxEnv, args...); err != nil {
			return err
		}
	}
	return nil
}

// CreateSnapshotCommit captures staged, unstaged, and untracked non-ignored changes in repoDir into an orphan commit
// using a temporary GIT_INDEX_FILE, leaving the repository's HEAD, branches, and real index untouched.
func CreateSnapshotCommit(ctx context.Context, repoDir string) (string, error) {
	idxPath, cleanup, err := prepareTempGitIndex(repoDir)
	if err != nil {
		return "", err
	}
	defer cleanup()
	idxEnv := []string{"GIT_INDEX_FILE=" + idxPath}

	if _, err := runGit(ctx, repoDir, idxEnv, "add", "-A"); err != nil {
		return "", err
	}
	if err := stripSensitiveFromIndex(ctx, repoDir, idxEnv); err != nil {
		return "", err
	}
	treeOut, err := runGit(ctx, repoDir, idxEnv, "write-tree")
	if err != nil {
		return "", err
	}
	treeSHA := strings.TrimSpace(treeOut)
	if treeSHA == "" {
		return "", errors.New("git write-tree returned empty SHA")
	}

	commitArgs := []string{"commit-tree", treeSHA, "-m", "nex teamwork snapshot"}
	if headOut, hErr := runGit(ctx, repoDir, nil, "rev-parse", "--verify", "HEAD"); hErr == nil {
		if headSHA := strings.TrimSpace(headOut); headSHA != "" {
			commitArgs = []string{"commit-tree", treeSHA, "-p", headSHA, "-m", "nex teamwork snapshot"}
		}
	}
	commitOut, err := runGit(ctx, repoDir, idxEnv, commitArgs...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(commitOut), nil
}

// CreateBundle writes a delta git bundle (against a matching ancestor from slotHeads) or falls back to a full bundle.
// Returns the bundle's advertised ref name (refs/nex-snap/<id>) and the baseSHA if a delta range was used.
func CreateBundle(ctx context.Context, repoDir, commitSHA string, slotHeads []string, outPath string) (refName string, baseSHA string, err error) {
	if strings.TrimSpace(commitSHA) == "" {
		return "", "", errors.New("commitSHA is required")
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", "", err
	}

	refName = SnapshotRefPrefix + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	if _, err := runGit(ctx, repoDir, nil, "update-ref", refName, commitSHA); err != nil {
		return "", "", err
	}
	defer func() {
		_, _ = runGit(context.Background(), repoDir, nil, "update-ref", "-d", refName)
	}()

	// Find any existing slot head that shares history with commitSHA so we can emit a tiny delta bundle.
	for _, head := range slotHeads {
		h := strings.TrimSpace(head)
		if h == "" {
			continue
		}
		if _, err := runGit(ctx, repoDir, nil, "cat-file", "-e", h+"^{commit}"); err != nil {
			continue
		}
		mbOut, err := runGit(ctx, repoDir, nil, "merge-base", h, commitSHA)
		if err != nil {
			continue
		}
		mb := strings.TrimSpace(mbOut)
		if mb != "" && mb != commitSHA {
			baseSHA = mb
			break
		}
	}

	revArg := refName
	if baseSHA != "" {
		revArg = baseSHA + ".." + refName
	}
	if _, err := runGit(ctx, repoDir, nil, "bundle", "create", outPath, revArg); err != nil {
		// Fall back to full self-contained bundle if delta range fails (e.g. shallow history boundary).
		baseSHA = ""
		if _, fullErr := runGit(ctx, repoDir, nil, "bundle", "create", outPath, refName); fullErr != nil {
			return "", "", fullErr
		}
	}
	return refName, baseSHA, nil
}

func loadSyncKeepEntries(slotDir string) []string {
	raw, err := os.ReadFile(filepath.Join(slotDir, ".nex-sync-keep"))
	if err != nil {
		return nil
	}
	var keep []string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		keep = append(keep, trimmed)
	}
	return keep
}

func stripUntrackedCachesFromIndex(ctx context.Context, slotDir string, idxEnv []string, baseCommitSHA string) error {
	rawStaged, err := runGit(ctx, slotDir, idxEnv, "ls-files", "--cached", "-z")
	if err != nil || rawStaged == "" {
		return err
	}
	baseFiles := make(map[string]bool)
	if baseTreeRaw, tErr := runGit(ctx, slotDir, nil, "ls-tree", "-r", "--name-only", "-z", baseCommitSHA); tErr == nil {
		for _, p := range strings.Split(baseTreeRaw, "\x00") {
			if p != "" {
				baseFiles[p] = true
			}
		}
	}
	keepList := loadSyncKeepEntries(slotDir)
	var toRemove []string
	for _, entry := range strings.Split(rawStaged, "\x00") {
		if entry == "" {
			continue
		}
		if !baseFiles[entry] && IsBuildCachePath(entry, keepList) {
			toRemove = append(toRemove, entry)
		}
	}
	const batchSize = 64
	for i := 0; i < len(toRemove); i += batchSize {
		end := i + batchSize
		if end > len(toRemove) {
			end = len(toRemove)
		}
		args := append([]string{"rm", "--cached", "-q", "--ignore-unmatch", "--"}, toRemove[i:end]...)
		if _, err := runGit(ctx, slotDir, idxEnv, args...); err != nil {
			return err
		}
	}
	return nil
}

// GeneratePatch computes a unified diff of all non-sensitive working tree changes inside slotDir relative to baseCommitSHA.
func GeneratePatch(ctx context.Context, slotDir, baseCommitSHA string) (fullDiff string, filesChanged, additions, deletions int, err error) {
	if strings.TrimSpace(baseCommitSHA) == "" {
		baseCommitSHA = "HEAD"
	}
	idxPath, cleanup, err := prepareTempGitIndex(slotDir)
	if err != nil {
		return "", 0, 0, 0, err
	}
	defer cleanup()
	idxEnv := []string{"GIT_INDEX_FILE=" + idxPath}

	if _, err := runGit(ctx, slotDir, idxEnv, "add", "-A"); err != nil {
		return "", 0, 0, 0, err
	}
	if err := stripSensitiveFromIndex(ctx, slotDir, idxEnv); err != nil {
		return "", 0, 0, 0, err
	}
	if err := stripUntrackedCachesFromIndex(ctx, slotDir, idxEnv, baseCommitSHA); err != nil {
		return "", 0, 0, 0, err
	}

	numOut, err := runGit(ctx, slotDir, idxEnv, "diff", "--cached", "--numstat", baseCommitSHA)
	if err != nil {
		return "", 0, 0, 0, err
	}
	for _, line := range strings.Split(strings.TrimSpace(numOut), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 3 {
			continue
		}
		filesChanged++
		if a, err := strconv.Atoi(fields[0]); err == nil {
			additions += a
		}
		if d, err := strconv.Atoi(fields[1]); err == nil {
			deletions += d
		}
	}
	if filesChanged == 0 {
		return "", 0, 0, 0, nil
	}

	diffOut, err := runGit(ctx, slotDir, idxEnv, "diff", "--cached", baseCommitSHA)
	if err != nil {
		return "", filesChanged, additions, deletions, err
	}
	return diffOut, filesChanged, additions, deletions, nil
}

// TruncateDiffPreview bounds diff preview strings so team.result payloads stay compact.
func TruncateDiffPreview(diff string) string {
	if len(diff) <= MaxDiffPreviewBytes {
		return diff
	}
	return diff[:MaxDiffPreviewBytes] + "\n... [diff truncated]"
}
