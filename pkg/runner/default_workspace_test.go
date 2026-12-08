package runner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureDefaultWorkspaceDirCreatesNexWorkspace(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	got := EnsureDefaultWorkspaceDir()
	want := filepath.Join(fakeHome, DefaultWorkspaceDirName)
	if got != want {
		t.Fatalf("EnsureDefaultWorkspaceDir() = %q, want %q", got, want)
	}
	info, err := os.Stat(want)
	if err != nil {
		t.Fatalf("expected %q to exist: %v", want, err)
	}
	if !info.IsDir() {
		t.Fatalf("expected %q to be a directory", want)
	}
}

func TestNewNodeDefaultsWorkspaceToNexWorkspace(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	node, err := NewNode(Config{
		RunnerID: "run_default_ws_test",
		DataDir:  filepath.Join(t.TempDir(), "runner-data"),
	})
	if err != nil {
		t.Fatalf("NewNode failed: %v", err)
	}
	defer node.Close()

	want := filepath.Join(fakeHome, DefaultWorkspaceDirName)
	if node.cfg.WorkspaceDefault != want {
		t.Fatalf("WorkspaceDefault = %q, want %q", node.cfg.WorkspaceDefault, want)
	}
	info, err := os.Stat(want)
	if err != nil || !info.IsDir() {
		t.Fatalf("expected default workspace dir %q to be created, err=%v", want, err)
	}
}
