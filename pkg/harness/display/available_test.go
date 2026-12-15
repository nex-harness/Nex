package display

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestManagerAvailableReflectsBackendPresence(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "display.sock")
	t.Setenv("NEX_DISPLAY_SOCKET", sock)
	t.Setenv("NEX_DISPLAY_BIN", filepath.Join(dir, "missing-nex-display"))

	// A real NexDisplay.app install would make the "absent" assertion meaningless.
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/Applications/NexDisplay.app/Contents/MacOS/NexDisplay"); err == nil {
			t.Skip("NexDisplay.app installed on this machine")
		}
	}

	m := NewManager("r1", nil, nil, nil, func([]byte) error { return nil })
	if m.Available() {
		t.Fatalf("Available() = true without socket or binary")
	}
	if err := os.WriteFile(sock, []byte{0}, 0o600); err != nil {
		t.Fatal(err)
	}
	if !m.Available() {
		t.Fatalf("Available() = false with socket present at %s", sock)
	}
}
