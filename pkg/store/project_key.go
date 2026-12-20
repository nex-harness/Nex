package store

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// ResolveProjectKey computes a portable, machine-independent project identifier for a workspace directory.
// Resolution order:
//  1. Canonical Git "origin" remote URL (e.g. "git:github.com/nex-harness/nex") so macOS/Linux Runners,
//     worktrees, and nested subdirectories share the same project memories.
//  2. Git repository root fallback ("gitroot:<basename>:<hash8>") when the repo has no origin remote.
//  3. Normalized path fallback ("path:<clean-slash-path>") for non-Git directories.
func ResolveProjectKey(workspacePath string) string {
	ws := strings.TrimSpace(workspacePath)
	if ws == "" {
		return ""
	}
	// If already a canonical project key, return as-is.
	if strings.HasPrefix(ws, "git:") || strings.HasPrefix(ws, "gitroot:") || strings.HasPrefix(ws, "path:") {
		return ws
	}
	abs, err := filepath.Abs(ws)
	if err != nil {
		abs = filepath.Clean(ws)
	}
	if gitRoot, gitCommonDir := locateGitRootAndCommonDir(abs); gitRoot != "" {
		if remote := readGitOriginRemote(gitCommonDir); remote != "" {
			if norm := normalizeGitRemoteURL(remote); norm != "" {
				return "git:" + norm
			}
		}
		base := strings.ToLower(filepath.Base(gitRoot))
		if base == "" || base == "." || base == "/" {
			base = "repo"
		}
		sum := sha256.Sum256([]byte(filepath.ToSlash(gitRoot)))
		return "gitroot:" + base + ":" + hex.EncodeToString(sum[:4])
	}
	return NormalizePathProjectKey(abs)
}

// NormalizePathProjectKey returns a deterministic path-based project key without touching the filesystem.
func NormalizePathProjectKey(workspacePath string) string {
	ws := strings.TrimSpace(workspacePath)
	if ws == "" {
		return ""
	}
	if strings.HasPrefix(ws, "git:") || strings.HasPrefix(ws, "gitroot:") || strings.HasPrefix(ws, "path:") {
		return ws
	}
	cleaned := filepath.ToSlash(filepath.Clean(ws))
	cleaned = strings.TrimRight(cleaned, "/")
	if cleaned == "" {
		cleaned = "/"
	}
	return "path:" + cleaned
}

// FindGitRoot walks upward from workspacePath looking for a .git directory or worktree .git file.
func FindGitRoot(workspacePath string) string {
	ws := strings.TrimSpace(workspacePath)
	if ws == "" {
		return ""
	}
	abs, err := filepath.Abs(ws)
	if err != nil {
		abs = filepath.Clean(ws)
	}
	root, _ := locateGitRootAndCommonDir(abs)
	return root
}

func locateGitRootAndCommonDir(absDir string) (gitRoot string, gitCommonDir string) {
	dir := absDir
	for {
		dotGit := filepath.Join(dir, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				return dir, dotGit
			}
			// Git worktree or submodule: `.git` is a text file containing `gitdir: <path>`.
			if raw, rErr := os.ReadFile(dotGit); rErr == nil {
				line := strings.TrimSpace(string(raw))
				if strings.HasPrefix(line, "gitdir:") {
					gd := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
					if !filepath.IsAbs(gd) {
						gd = filepath.Clean(filepath.Join(dir, gd))
					}
					commonDir := gd
					if cdRaw, cdErr := os.ReadFile(filepath.Join(gd, "commondir")); cdErr == nil {
						cd := strings.TrimSpace(string(cdRaw))
						if cd != "" {
							if !filepath.IsAbs(cd) {
								cd = filepath.Clean(filepath.Join(gd, cd))
							}
							commonDir = cd
						}
					}
					return dir, commonDir
				}
			}
			return dir, ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ""
		}
		dir = parent
	}
}

func readGitOriginRemote(gitCommonDir string) string {
	if gitCommonDir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(gitCommonDir, "config"))
	if err != nil {
		return ""
	}
	inOrigin := false
	var firstRemoteURL string
	inAnyRemote := false
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.TrimSpace(line[1 : len(line)-1])
			inOrigin = strings.EqualFold(sec, `remote "origin"`)
			inAnyRemote = strings.HasPrefix(strings.ToLower(sec), `remote "`)
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		if !strings.EqualFold(k, "url") || v == "" {
			continue
		}
		if inOrigin {
			return v
		}
		if inAnyRemote && firstRemoteURL == "" {
			firstRemoteURL = v
		}
	}
	return firstRemoteURL
}

// normalizeGitRemoteURL canonicalizes SSH, SCP-style, and HTTPS Git remote URLs to `host/owner/repo`.
func normalizeGitRemoteURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip SCP-like syntax: git@github.com:owner/repo.git
	if !strings.Contains(s, "://") {
		if at := strings.IndexByte(s, '@'); at >= 0 {
			s = s[at+1:]
		}
		if colon := strings.IndexByte(s, ':'); colon > 0 {
			host := strings.ToLower(strings.TrimSpace(s[:colon]))
			path := strings.Trim(strings.TrimSpace(s[colon+1:]), "/")
			path = strings.TrimSuffix(path, ".git")
			if host != "" && path != "" {
				return host + "/" + strings.ToLower(path)
			}
		}
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	path := strings.Trim(u.Path, "/")
	path = strings.TrimSuffix(path, ".git")
	if host == "" || path == "" {
		return ""
	}
	return host + "/" + strings.ToLower(path)
}
