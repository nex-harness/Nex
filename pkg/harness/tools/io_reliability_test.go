package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestToolIOBashFullLog(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	data := append(bytes.Repeat([]byte("a"), 8192), bytes.Repeat([]byte("b"), 8192)...)
	data = append(data, bytes.Repeat([]byte("c"), 4096)...)
	for _, chunk := range []int{len(data), 4096} {
		c := newBoundedCollector(maxInlineOutputBytes, nil, nil)
		for i := 0; i < len(data); i += chunk {
			if _, err := c.Write(data[i : i+chunk]); err != nil {
				t.Fatal(err)
			}
		}
		_, path, total := c.Finalize()
		actual, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(actual, data) {
			t.Errorf("chunk=%d, supplied=%d, reported=%d, saved=%d", chunk, len(data), total, len(actual))
		}
	}
}

func TestToolIOWritePreservesSibling(t *testing.T) {
	ws := t.TempDir()
	sibling := filepath.Join(ws, "note.nex.tmp")
	if err := os.WriteFile(sibling, []byte("previous work"), 0600); err != nil {
		t.Fatal(err)
	}
	res, err := NewWriteToolWithTracker(NewFileStateTracker()).Execute(context.Background(), ws, json.RawMessage(`{"file_path":"note","content":"new"}`), nil)
	if err == nil && !res.IsError {
		data, err := os.ReadFile(sibling)
		if err != nil || string(data) != "previous work" {
			t.Fatalf("write succeeded, pre-existing sibling preserved=false (missing=%v)", os.IsNotExist(err))
		}
	}
}

func BenchmarkToolIOSmallRead(b *testing.B) {
	for _, s := range []struct {
		name  string
		lines int
	}{{"1KiB", 16}, {"8MiB", 131072}} {
		b.Run(s.name, func(b *testing.B) {
			ws := b.TempDir()
			data := bytes.Repeat(append(bytes.Repeat([]byte("x"), 63), '\n'), s.lines)
			if err := os.WriteFile(filepath.Join(ws, "fixture"), data, 0600); err != nil {
				b.Fatal(err)
			}
			tool := NewReadToolWithTracker(NewFileStateTracker())
			args := json.RawMessage(`{"file_path":"fixture","offset":1,"limit":10}`)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if r, err := tool.Execute(context.Background(), ws, args, nil); err != nil || r.IsError {
					b.Fatal("read failed")
				}
			}
		})
	}
}
func TestToolIOGrepLongLine(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	data := append(bytes.Repeat([]byte("x"), 3<<20), []byte("\nsearch-marker\n")...)
	if err := os.WriteFile(filepath.Join(dir, "input.txt"), data, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := NewGrepTool().Execute(context.Background(), dir, json.RawMessage(`{"pattern":"search-marker","path":"input.txt"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsError && strings.TrimSpace(got.Output) == "(no matches found)" {
		t.Fatalf("Go fallback lost marker on line 2 after a 3 MiB line, returned %q", got.Output)
	}
}

func TestToolIOBackgroundOutputGap(t *testing.T) {
	mgr := NewBackgroundTaskManager()
	task := &bgTask{id: "fake"}
	mgr.tasks[task.id] = task
	data := bytes.Repeat([]byte("z"), 600*1024)
	if _, err := task.Write(data); err != nil {
		t.Fatal(err)
	}
	result, err := NewTaskOutputTool(mgr).Execute(context.Background(), "", json.RawMessage(`{"task_id":"fake","block":false}`), nil)
	if err != nil || result.IsError {
		t.Fatalf("fixture failed, err=%v", err)
	}
	_, body, _ := strings.Cut(result.Output, "\n\n")
	if len(body) < len(data) && strings.Trim(body, "z") == "" && strings.HasPrefix(result.Output, "Task fake [running]\n\n") && len(result.Metadata) == 3 {
		t.Fatalf("unread=%d, delivered=%d, no loss marker or metadata", len(data), len(body))
	}
}

func TestToolIOBackgroundDisplay(t *testing.T) {
	const marker = "synthetic-review-marker"
	env := map[string]string{"DISPLAY_MARKER": marker}
	mgr := NewBackgroundTaskManager()
	mgr.SetExtraEnv(env, NewSecretRedactor(env))
	defer mgr.StopAll()
	ch := make(chan BackgroundTaskSnapshot, 1)
	mgr.SetCallbacks(nil, func(s BackgroundTaskSnapshot) { ch <- s })
	mgr.Start(t.TempDir(), "echo "+marker, 3*time.Second)
	select {
	case completed := <-ch:
		if completed.Status != "completed" || !strings.Contains(completed.OutputTail, "REDACTED") {
			t.Fatalf("fixture mismatch, status=%v", completed.Status)
		}
		if strings.Contains(completed.Command, marker) {
			t.Fatal("synthetic literal redacted in OutputTail but present in completion Command")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fixture timeout")
	}
}
