package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nex-harness/nex/pkg/ai"
)

type writeArgs struct {
	FilePath string `json:"file_path"`
	Content  string `json:"content"`
}

// WriteTool creates or atomically overwrites a file in the workspace.
type WriteTool struct {
	tracker *FileStateTracker
}

func NewWriteTool() *WriteTool { return &WriteTool{} }

func NewWriteToolWithTracker(tracker *FileStateTracker) *WriteTool {
	return &WriteTool{tracker: tracker}
}

func (t *WriteTool) Name() string                      { return "write" }
func (t *WriteTool) Category() string                  { return "system" }
func (t *WriteTool) IsReadOnly(_ json.RawMessage) bool { return false }

func (t *WriteTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "write",
		Category:    "system",
		Description: "Create a new file, or replace an existing file in full, with the exact `content` provided. Parent directories are created automatically and the write is atomic.\n\n- Use `write` only for new files or complete rewrites. For partial or targeted changes to an existing file, prefer `edit`, which preserves the rest of the file and returns a diff.\n- `content` must be the complete final file body; this tool does not append.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"file_path": {"type": "string", "description": "Absolute or workspace-relative path to write"},
				"content": {"type": "string", "description": "Complete file content"}
			},
			"required": ["file_path", "content"]
		}`),
	}
}

func (t *WriteTool) Execute(_ context.Context, workDir string, rawArgs json.RawMessage, _ UpdateFunc) (Result, error) {
	var args writeArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return Result{Output: "invalid write arguments: " + err.Error(), IsError: true}, nil
	}
	if strings.TrimSpace(args.FilePath) == "" {
		return Result{Output: "file_path is required", IsError: true}, nil
	}

	absPath := ResolvePath(workDir, args.FilePath)
	unlock := t.tracker.LockFile(absPath)
	defer unlock()

	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return Result{Output: fmt.Sprintf("mkdir parent failed: %v", err), IsError: true}, nil
	}

	perm := os.FileMode(0o644)
	var oldContent string
	if info, err := os.Stat(absPath); err == nil && !info.IsDir() {
		if guardErr := t.tracker.CheckBeforeModify(absPath, info, "overwriting"); guardErr != nil {
			return Result{Output: guardErr.Error(), IsError: true}, nil
		}
		perm = info.Mode().Perm()
		if prev, err := os.ReadFile(absPath); err == nil && !isBinaryBytes(prev) {
			oldContent = strings.ReplaceAll(string(prev), "\r\n", "\n")
		}
	}

	if err := replaceFile(absPath, []byte(args.Content), perm); err != nil {
		return Result{Output: fmt.Sprintf("write %s failed: %v", args.FilePath, err), IsError: true}, nil
	}
	t.tracker.RecordStat(absPath)

	newNorm := strings.ReplaceAll(args.Content, "\r\n", "\n")
	relName := args.FilePath
	if workDir != "" {
		if rel, err := filepath.Rel(workDir, absPath); err == nil && !strings.HasPrefix(rel, "..") {
			relName = filepath.ToSlash(rel)
		}
	}
	diff, adds, dels := GenerateUnifiedDiff(relName, oldContent, newNorm)
	lineCount := strings.Count(newNorm, "\n") + 1

	return Result{
		Output:    fmt.Sprintf("Wrote %s (%d bytes, %d lines)", relName, len(args.Content), lineCount),
		Diff:      diff,
		Additions: adds,
		Deletions: dels,
	}, nil
}

// Use a unique sibling and never fall back to truncating the original file.
func replaceFile(path string, data []byte, mode os.FileMode) error {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".nex-write-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
