package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/nex-harness/nex/pkg/ai"
)

type readArgs struct {
	FilePath string `json:"file_path"`
	Offset   int    `json:"offset,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// ReadTool reads text files with line numbers or image files as base64 multimodal blocks.
type ReadTool struct {
	tracker *FileStateTracker
}

func NewReadTool() *ReadTool { return &ReadTool{} }

func NewReadToolWithTracker(tracker *FileStateTracker) *ReadTool {
	return &ReadTool{tracker: tracker}
}

func (t *ReadTool) Name() string     { return "read" }
func (t *ReadTool) Category() string { return "system" }
func (t *ReadTool) IsReadOnly(_ json.RawMessage) bool {
	return true
}

func (t *ReadTool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "read",
		Category:    "system",
		Description: "Read a local file (default up to 2000 lines, 1-based line-numbered). Use `offset`/`limit` to slice large files. Also reads PNG/JPG/GIF/WEBP images and PDF text. Do not re-read right after `edit`/`write`.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"file_path": {"type": "string", "description": "Absolute or workspace-relative file path"},
				"offset": {"type": "integer", "description": "1-based start line"},
				"limit": {"type": "integer", "description": "Max lines to return (default 2000)"}
			},
			"required": ["file_path"]
		}`),
	}
}

func isImageExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	default:
		return false
	}
}

func previewTextHeader(header []byte) string {
	if len(header) == 0 || isBinaryBytes(header) {
		return ""
	}
	trimmed := bytes.TrimSpace(header)
	if len(trimmed) == 0 {
		return ""
	}
	if len(trimmed) > 120 {
		n := 120
		for n > 0 && !utf8.RuneStart(trimmed[n]) {
			n--
		}
		trimmed = trimmed[:n]
	}
	s := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		return r
	}, string(trimmed))
	return strings.TrimSpace(s)
}

func isBinaryBytes(data []byte) bool {
	sniff := data
	if len(sniff) > 8192 {
		sniff = sniff[:8192]
	}
	return bytes.IndexByte(sniff, 0) >= 0
}

func (t *ReadTool) Execute(ctx context.Context, workDir string, rawArgs json.RawMessage, _ UpdateFunc) (Result, error) {
	var args readArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return Result{Output: "invalid read arguments: " + err.Error(), IsError: true}, nil
	}
	if strings.TrimSpace(args.FilePath) == "" {
		return Result{Output: "file_path is required", IsError: true}, nil
	}

	absPath := ResolvePath(workDir, args.FilePath)
	info, err := os.Stat(absPath)
	if err != nil {
		return Result{Output: fmt.Sprintf("cannot access %s: %v", args.FilePath, err), IsError: true}, nil
	}
	if info.IsDir() {
		return Result{Output: fmt.Sprintf("%s is a directory, not a file", args.FilePath), IsError: true}, nil
	}
	if info.Size() > 20*1024*1024 {
		return Result{Output: fmt.Sprintf("file %s is too large (%d bytes); use grep or bash head/tail", args.FilePath, info.Size()), IsError: true}, nil
	}

	f, err := os.Open(absPath)
	if err != nil {
		return Result{Output: fmt.Sprintf("read %s failed: %v", args.FilePath, err), IsError: true}, nil
	}
	defer f.Close()
	size := 8192
	if info.Mode().IsRegular() && info.Size() > 0 {
		size = min(size, int(info.Size()))
	}
	reader := bufio.NewReaderSize(f, size)
	header, err := reader.Peek(size)
	if err != nil && err != io.EOF {
		return Result{}, err
	}
	mime := ai.DetectImageMIME(header)
	if mime == "" && isImageExtension(absPath) {
		ext := strings.ToLower(filepath.Ext(absPath))
		if info.Size() == 0 {
			return Result{Output: fmt.Sprintf("cannot read %s as image: file has %s extension but is empty (0 bytes)", args.FilePath, ext), IsError: true}, nil
		}
		if preview := previewTextHeader(header); preview != "" {
			return Result{Output: fmt.Sprintf("cannot read %s as image: file has %s extension but is not a valid PNG/JPEG/GIF/WEBP image (starts with text %q, %d bytes)", args.FilePath, ext, preview, info.Size()), IsError: true}, nil
		}
		return Result{Output: fmt.Sprintf("cannot read %s as image: file has %s extension but is not a valid PNG/JPEG/GIF/WEBP image (%d bytes)", args.FilePath, ext, info.Size()), IsError: true}, nil
	}
	if mime == "" && !isPDFFile(absPath, header) {
		if isBinaryBytes(header) {
			return Result{Output: fmt.Sprintf("cannot read binary file %s (%d bytes)", args.FilePath, info.Size()), IsError: true}, nil
		}
		if bytes.HasPrefix(header, utf8BOM) {
			_, _ = reader.Discard(len(utf8BOM))
		}
		res, err := readTextRange(ctx, reader, args)
		if err == nil && !res.IsError {
			t.tracker.RecordRead(absPath, info)
		}
		return res, err
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		return Result{}, err
	}
	t.tracker.RecordRead(absPath, info)
	if mime != "" {
		validMime, vErr := ai.ValidateImageBytes(raw)
		if vErr != nil {
			return Result{Output: fmt.Sprintf("cannot read %s as image: %v (%d bytes)", args.FilePath, vErr, len(raw)), IsError: true}, nil
		}
		b64 := base64.StdEncoding.EncodeToString(raw)
		return Result{
			Output:      fmt.Sprintf("Read image %s (%s, %d bytes)", args.FilePath, validMime, len(raw)),
			ExtraBlocks: []ai.ContentBlock{ai.ImageBase64Block(validMime, b64)},
		}, nil
	}

	pdfText, pageCount := extractPDFText(ctx, absPath, raw)
	inline, spillPath := SpillLargeOutput("pdf", pdfText, defaultSpillMaxChars)
	meta := map[string]any{"format": "pdf", "pages": pageCount}
	if spillPath != "" {
		meta["spill_path"] = spillPath
	}
	return Result{
		Output:   fmt.Sprintf("Read PDF %s (%d pages, %d bytes):\n\n%s", args.FilePath, pageCount, len(raw), inline),
		Metadata: meta,
	}, nil
}

// ReadSlice bounds memory for long lines. Count remaining lines without
// retaining them so the existing continuation hint stays accurate.
func readTextRange(ctx context.Context, r *bufio.Reader, args readArgs) (Result, error) {
	start, limit := max(args.Offset, 1), args.Limit
	if limit <= 0 {
		limit = 2000
	}
	var sb strings.Builder
	total, shown := 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		line, err := r.ReadSlice('\n')
		if len(line) == 0 && err == io.EOF {
			break
		}
		total++
		if total >= start && shown < limit {
			line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
			truncated := len(line) > 2000
			if truncated {
				n := 2000
				for n > 0 && !utf8.RuneStart(line[n]) {
					n--
				}
				line = line[:n]
			}
			fmt.Fprintf(&sb, "%6d\t%s", total, line)
			if truncated {
				sb.WriteString("... [line truncated]")
			}
			sb.WriteByte('\n')
			shown++
		}
		for err == bufio.ErrBufferFull {
			_, err = r.ReadSlice('\n')
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return Result{}, err
		}
	}
	if total == 0 {
		return Result{Output: "(empty file)"}, nil
	}
	if start > total {
		return Result{Output: fmt.Sprintf("offset %d exceeds file length (%d lines)", start, total), IsError: true}, nil
	}
	if left := total - start + 1 - shown; left > 0 {
		fmt.Fprintf(&sb, "\n... [%d more lines; total %d lines]", left, total)
	}
	return Result{Output: strings.TrimRight(sb.String(), "\n")}, nil
}
