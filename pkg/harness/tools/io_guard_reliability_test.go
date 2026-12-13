package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A symlinked path must stay a symlink: the atomic replace writes through to the
// real target instead of clobbering the link with a regular file.
func TestWriteToolKeepsSymlinkAndTarget(t *testing.T) {
	ws := t.TempDir()
	target := filepath.Join(ws, "target.txt")
	if err := os.WriteFile(target, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(ws, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	tracker := NewFileStateTracker()
	rt := NewReadToolWithTracker(tracker)
	if res, err := rt.Execute(context.Background(), ws, json.RawMessage(`{"file_path":"link.txt"}`), nil); err != nil || res.IsError {
		t.Fatalf("read through symlink failed: %+v err=%v", res, err)
	}

	res, err := NewWriteToolWithTracker(tracker).Execute(context.Background(), ws, json.RawMessage(`{"file_path":"link.txt","content":"new\n"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("write through symlink failed: %+v err=%v", res, err)
	}

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("write replaced the symlink with a %v file", info.Mode())
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "new\n" {
		t.Fatalf("symlink target not updated, got %q err=%v", string(got), err)
	}
}

// The streamed reader must keep the pre-existing contract: BOM stripped, CRLF
// normalized, 1-based `cat -n` numbering, and an accurate total-line hint.
func TestReadToolStreamedRangeKeepsLineNumbersAndTotals(t *testing.T) {
	ws := t.TempDir()
	body := "\xEF\xBB\xBFone\r\ntwo\r\nthree\r\nfour\r\nfive\r\n"
	if err := os.WriteFile(filepath.Join(ws, "crlf.txt"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// A single line longer than the reader buffer must truncate with a marker
	// and must not be counted twice.
	long := strings.Repeat("y", 20000)
	if err := os.WriteFile(filepath.Join(ws, "long.txt"), []byte("head\n"+long+"\ntail\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := NewReadToolWithTracker(NewFileStateTracker())

	res, err := rt.Execute(context.Background(), ws, json.RawMessage(`{"file_path":"crlf.txt","offset":2,"limit":2}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("read failed: %+v err=%v", res, err)
	}
	if !strings.Contains(res.Output, "     2\ttwo") || !strings.Contains(res.Output, "     3\tthree") {
		t.Fatalf("expected numbered lines 2-3, got:\n%s", res.Output)
	}
	if strings.Contains(res.Output, "\r") || strings.Contains(res.Output, "\xEF\xBB\xBF") {
		t.Fatalf("CRLF/BOM leaked into output: %q", res.Output)
	}
	if !strings.Contains(res.Output, "... [2 more lines; total 5 lines]") {
		t.Fatalf("expected accurate continuation hint, got:\n%s", res.Output)
	}

	resLong, err := rt.Execute(context.Background(), ws, json.RawMessage(`{"file_path":"long.txt","offset":1,"limit":3}`), nil)
	if err != nil || resLong.IsError {
		t.Fatalf("long-line read failed: %+v err=%v", resLong, err)
	}
	if !strings.Contains(resLong.Output, "... [line truncated]") || len(resLong.Output) > 4096 {
		t.Fatalf("expected bounded truncated line, got len=%d", len(resLong.Output))
	}
	if !strings.Contains(resLong.Output, "     2\t") || !strings.Contains(resLong.Output, "     3\ttail") {
		t.Fatalf("line numbering drifted after an over-long line:\n%s", resLong.Output)
	}

	beyond, err := rt.Execute(context.Background(), ws, json.RawMessage(`{"file_path":"crlf.txt","offset":99}`), nil)
	if err != nil || !beyond.IsError || !strings.Contains(beyond.Output, "offset 99 exceeds file length (5 lines)") {
		t.Fatalf("expected offset-beyond-EOF error, got %+v err=%v", beyond, err)
	}
}

// Finished background tasks must be retained for task_output, but only boundedly.
func TestBackgroundTaskCompletedRetentionIsBounded(t *testing.T) {
	const started = 40
	mgr := NewBackgroundTaskManager()
	defer mgr.StopAll()

	done := make(chan struct{}, started)
	mgr.SetCallbacks(nil, func(BackgroundTaskSnapshot) { done <- struct{}{} })

	var ids []string
	for i := 0; i < started; i++ {
		ids = append(ids, mgr.Start(t.TempDir(), "true", 10*time.Second))
	}
	for i := 0; i < started; i++ {
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatalf("background task %d never completed", i)
		}
	}

	// Eviction follows completion order, not start order, so assert on counts.
	mgr.mu.Lock()
	retained := 0
	for _, id := range ids {
		if _, ok := mgr.tasks[id]; ok {
			retained++
		}
	}
	total := len(mgr.tasks)
	mgr.mu.Unlock()

	if total > 32 || retained > 32 {
		t.Fatalf("finished tasks retained unboundedly: total=%d started=%d", total, retained)
	}
	if retained >= started || retained == 0 {
		t.Fatalf("expected bounded eviction of %d finished tasks, retained=%d", started, retained)
	}
}
