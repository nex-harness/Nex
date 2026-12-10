package workspacesync

import (
	"path/filepath"
	"strings"
)

var defaultProtectedCacheDirs = []string{
	"node_modules",
	"target",
	".cargo",
	".venv",
	"vendor",
	"build",
	"dist",
	".gradle",
	".next",
}

// IsSensitivePath reports whether relPath matches Nex's mandatory secret/credential exclusion rules.
// Matching paths are never bundled, archived, or returned in patches—even if previously tracked by Git.
func IsSensitivePath(relPath string) bool {
	norm := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	norm = strings.TrimPrefix(norm, "./")
	if norm == "" {
		return false
	}
	parts := strings.Split(norm, "/")
	base := strings.ToLower(parts[len(parts)-1])
	if base == ".env" || strings.HasPrefix(base, ".env.") || base == ".npmrc" || base == ".netrc" || base == ".pypirc" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".pem", ".key", ".p12", ".pfx", ".mobileprovision", ".keystore", ".jks":
		return true
	}
	for _, seg := range parts {
		l := strings.ToLower(seg)
		if l == ".ssh" || l == ".gnupg" {
			return true
		}
	}
	return false
}

// IsBuildCachePath reports whether relPath lies inside a standard dependency or build cache directory.
func IsBuildCachePath(relPath string, extraKeep []string) bool {
	norm := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	norm = strings.TrimPrefix(norm, "./")
	if norm == "" {
		return false
	}
	parts := strings.Split(norm, "/")
	for _, seg := range parts {
		for _, d := range defaultProtectedCacheDirs {
			if seg == d {
				return true
			}
		}
		for _, k := range extraKeep {
			clean := strings.TrimSuffix(strings.TrimSpace(k), "/")
			if clean != "" && (seg == clean || norm == clean || strings.HasPrefix(norm, clean+"/")) {
				return true
			}
		}
	}
	return false
}
