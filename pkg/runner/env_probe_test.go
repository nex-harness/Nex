package runner

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSanitizeAndNormalizeGitRemoteURL(t *testing.T) {
	got := SanitizeGitRemoteURL("https://oauth2:glpat-secret123@gitlab.example.com/team/repo.git")
	want := "https://gitlab.example.com/team/repo.git"
	if got != want {
		t.Fatalf("SanitizeGitRemoteURL got %q want %q", got, want)
	}

	n1 := NormalizeGitRemoteURL("git@github.com:Nex-Harness/Nex.git")
	n2 := NormalizeGitRemoteURL("https://token@github.com/nex-harness/nex")
	if n1 != "github.com/nex-harness/nex" || n1 != n2 {
		t.Fatalf("NormalizeGitRemoteURL mismatch: n1=%q n2=%q", n1, n2)
	}
}

func TestProbeRunnerEnvironment(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "sample-repo")
	if _, err := exec.LookPath("git"); err == nil {
		_ = exec.Command("git", "init", repoDir).Run()
		_ = exec.Command("git", "-C", repoDir, "remote", "add", "origin", "https://user:secret@github.com/nex/demo.git").Run()
	}

	prof := ProbeRunnerEnvironment(context.Background(), tmp, []string{"github", "custom", "github"}, true)
	if prof == nil {
		t.Fatal("expected non-nil profile")
	}
	if prof.OS != runtime.GOOS || prof.Arch != runtime.GOARCH || prof.CPUCores <= 0 {
		t.Fatalf("unexpected basic hardware info: %+v", prof)
	}
	if !prof.BrowserReady {
		t.Fatal("expected BrowserReady true")
	}
	if len(prof.LocalMCPs) != 2 || prof.LocalMCPs[0] != "custom" || prof.LocalMCPs[1] != "github" {
		t.Fatalf("expected sorted deduplicated LocalMCPs, got %+v", prof.LocalMCPs)
	}
	for _, repo := range prof.KnownRepos {
		if repo.Path == repoDir && repo.RemoteURL != "https://github.com/nex/demo.git" {
			t.Fatalf("expected sanitized remote URL, got %q", repo.RemoteURL)
		}
	}
}
