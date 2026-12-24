package acp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// ImageModelPrefix identifies virtual image generation models backed by an ACP agent.
	ImageModelPrefix = "acp:"

	maxACPImageFileBytes  = 12 * 1024 * 1024
	maxACPImageTotalBytes = 12 * 1024 * 1024
)

// BuiltinImageAgentOrder defines default priority when selecting an ACP image fallback.
var BuiltinImageAgentOrder = []string{"agy", "grok", "codex"}

// SupportsBuiltinImageGen reports whether a built-in ACP agent exposes native image
// generation / editing tools out of the box (and is therefore enabled in the image
// model pool by default unless explicitly disabled by the user).
func SupportsBuiltinImageGen(agentID string) bool {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "agy", "grok", "codex":
		return true
	default:
		return false
	}
}

// ImageModelID returns the canonical virtual image model ID for an ACP agent (e.g. "acp:agy").
func ImageModelID(agentID string) string {
	return ImageModelPrefix + strings.ToLower(strings.TrimSpace(agentID))
}

// AgentFromImageModel parses a virtual ACP image model identifier such as
// "acp:agy", "acp:agy::default", or "acp:agy/nano-banana" into its validated agent ID.
func AgentFromImageModel(modelID string) (string, bool) {
	trimmed := strings.TrimSpace(modelID)
	if len(trimmed) <= len(ImageModelPrefix) || !strings.EqualFold(trimmed[:len(ImageModelPrefix)], ImageModelPrefix) {
		return "", false
	}
	rest := trimmed[len(ImageModelPrefix):]
	if idx := strings.Index(rest, "::"); idx >= 0 {
		rest = rest[:idx]
	}
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		rest = rest[:idx]
	}
	rest = strings.ToLower(strings.TrimSpace(rest))
	if !ValidAgent(rest) {
		return "", false
	}
	return rest, true
}

// ImageModelDisplayName returns a human-readable label for an ACP image backend.
func ImageModelDisplayName(agentID, fallbackName string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "agy":
		return "Antigravity (Nano Banana)"
	case "grok":
		return "Grok Build (Imagine)"
	case "codex":
		return "Codex (GPT Image)"
	default:
		name := strings.TrimSpace(fallbackName)
		if name == "" {
			name = strings.TrimSpace(agentID)
		}
		return name + " (ACP Image)"
	}
}

// ImageModelHint returns a short capability description surfaced to the LLM in generate_image.
func ImageModelHint(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "agy":
		return "Antigravity built-in Nano Banana image generation & editing (ACP)"
	case "grok":
		return "Grok Build built-in image_gen & image_edit (ACP)"
	case "codex":
		return "Codex built-in GPT Image generation & editing (ACP)"
	default:
		return "External ACP agent image generation & editing"
	}
}

// ImageInput carries one decoded reference image for editing or visual guidance.
type ImageInput struct {
	Data     []byte
	MimeType string
}

// ImageOutput carries one generated raster image returned by an ACP agent.
type ImageOutput struct {
	Data     []byte
	MimeType string
}

// ImageGenOptions configures a one-shot ACP image generation or editing call.
type ImageGenOptions struct {
	AgentID     string
	Command     string
	Prompt      string
	RefImages   []ImageInput
	Size        string
	AspectRatio string
	Quality     string
	Count       int
}

// ImageGenOutput holds the generated images and optional assistant notes.
type ImageGenOutput struct {
	Images []ImageOutput
	Notes  []string
}

// GenerateImage executes a one-shot, isolated ACP session asking the specified ACP agent
// to generate or edit raster image(s) using its built-in image tool, then collects the
// resulting image bytes from disk and/or inline ACP image blocks.
func GenerateImage(ctx context.Context, opts ImageGenOptions) (*ImageGenOutput, error) {
	agentID := strings.ToLower(strings.TrimSpace(opts.AgentID))
	if !ValidAgent(agentID) {
		return nil, fmt.Errorf("ACP image: invalid agent %q", opts.AgentID)
	}
	prompt := strings.TrimSpace(opts.Prompt)
	if prompt == "" {
		return nil, errors.New("ACP image: prompt is required")
	}

	tmpDir, err := os.MkdirTemp("", "nex-acp-img-*")
	if err != nil {
		return nil, fmt.Errorf("ACP image: create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	// Materialize reference images inside the isolated workspace so tools that accept
	// local file paths (e.g. image_edit, Nano Banana, codex imagegen) can read them.
	refPaths := make([]string, 0, len(opts.RefImages))
	refPathSet := make(map[string]bool, len(opts.RefImages))
	for i, img := range opts.RefImages {
		if len(img.Data) == 0 {
			continue
		}
		mime := normalizeImageMime(img.MimeType, img.Data)
		ext := extFromImageMime(mime)
		refPath := filepath.Join(tmpDir, fmt.Sprintf("ref-%d%s", i+1, ext))
		if wErr := os.WriteFile(refPath, img.Data, 0o600); wErr != nil {
			return nil, fmt.Errorf("ACP image: write reference image %d: %w", i+1, wErr)
		}
		refPaths = append(refPaths, refPath)
		refPathSet[filepath.Clean(refPath)] = true
	}

	outPath := filepath.Join(tmpDir, "output.png")
	launchCmd := imageLaunchCommand(agentID, opts.Command)

	var (
		mu          sync.Mutex
		inlineImgs  []ImageOutput
		textChunks  []string
		toolOutputs []string
	)

	handler := func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "session/request_permission":
			return acpImageAutoApprove(params), nil
		case "session/update":
			imgs, txt, tOut := extractACPImageUpdate(params)
			mu.Lock()
			if len(imgs) > 0 {
				inlineImgs = append(inlineImgs, imgs...)
			}
			if txt != "" {
				textChunks = append(textChunks, txt)
			}
			if tOut != "" {
				toolOutputs = append(toolOutputs, tOut)
			}
			mu.Unlock()
			return nil, nil
		default:
			return nil, fmt.Errorf("unsupported ACP method %q", method)
		}
	}

	client, err := StartWithCommand(ctx, agentID, launchCmd, tmpDir, handler)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	setupCtx, setupCancel := context.WithTimeout(ctx, 45*time.Second)
	var sessionRes struct {
		SessionID string `json:"sessionId"`
	}
	// Pass zero MCP servers so the image worker cannot recurse into Nex tools.
	err = client.Call(setupCtx, "session/new", map[string]any{
		"cwd":        tmpDir,
		"mcpServers": []any{},
	}, &sessionRes)
	setupCancel()
	if err != nil {
		return nil, fmt.Errorf("ACP image session/new: %w", err)
	}
	if strings.TrimSpace(sessionRes.SessionID) == "" {
		return nil, errors.New("ACP image: missing session ID")
	}

	promptText := buildACPImagePrompt(agentID, opts, refPaths, outPath)
	promptBlocks := []map[string]any{
		{"type": "text", "text": promptText},
	}
	if client.Capabilities().Image {
		for _, img := range opts.RefImages {
			if len(img.Data) == 0 {
				continue
			}
			mime := normalizeImageMime(img.MimeType, img.Data)
			promptBlocks = append(promptBlocks, map[string]any{
				"type":     "image",
				"data":     base64.StdEncoding.EncodeToString(img.Data),
				"mimeType": mime,
			})
		}
	}

	startTime := time.Now()
	var promptRes struct {
		StopReason string `json:"stopReason"`
	}
	err = client.Call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionRes.SessionID,
		"prompt":    promptBlocks,
	}, &promptRes)
	if ctx.Err() != nil {
		_ = client.Notify("session/cancel", map[string]any{"sessionId": sessionRes.SessionID})
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("ACP image session/prompt: %w", err)
	}
	if promptRes.StopReason != "" && promptRes.StopReason != "end_turn" {
		return nil, fmt.Errorf("ACP image: agent stopped (%s)", promptRes.StopReason)
	}

	mu.Lock()
	collectedInline := append([]ImageOutput(nil), inlineImgs...)
	assistantText := strings.TrimSpace(strings.Join(textChunks, ""))
	allToolText := strings.Join(toolOutputs, "\n")
	mu.Unlock()

	images, totalBytes := collectGeneratedImages(tmpDir, outPath, refPathSet, startTime, collectedInline, allToolText+"\n"+assistantText)
	if len(images) == 0 {
		if assistantText != "" {
			snippet := assistantText
			if len(snippet) > 400 {
				snippet = snippet[:400] + "..."
			}
			return nil, fmt.Errorf("ACP image (%s) produced no raster image file (response: %s)", agentID, snippet)
		}
		return nil, fmt.Errorf("ACP image (%s) produced no raster image", agentID)
	}
	if totalBytes > maxACPImageTotalBytes {
		return nil, fmt.Errorf("ACP image output exceeds %d MiB transfer limit", maxACPImageTotalBytes/(1024*1024))
	}

	var notes []string
	if assistantText != "" {
		notes = append(notes, assistantText)
	}
	return &ImageGenOutput{
		Images: images,
		Notes:  notes,
	}, nil
}

func imageLaunchCommand(agentID, baseCommand string) string {
	switch agentID {
	case "agy":
		cmd, _ := CommandForMode("agy", baseCommand, ModeFullAccess)
		return cmd
	case "grok":
		cmd, _ := CommandForMode("grok", baseCommand, "bypassPermissions")
		return cmd
	default:
		return baseCommand
	}
}

func buildACPImagePrompt(agentID string, opts ImageGenOptions, refPaths []string, outPath string) string {
	var sb strings.Builder
	isEdit := len(refPaths) > 0
	if isEdit {
		sb.WriteString("Edit the provided reference image(s) according to the instructions below and save the final raster image.\n")
	} else {
		sb.WriteString("Generate a raster image according to the instructions below and save the final image file.\n")
	}

	switch agentID {
	case "agy":
		sb.WriteString("- Use your built-in `image-generator` subagent (Nano Banana) to generate or edit the image.\n")
	case "grok":
		if isEdit {
			sb.WriteString("- Use your built-in `image_edit` tool (or `image_gen` if needed) to edit the image.\n")
		} else {
			sb.WriteString("- Use your built-in `image_gen` tool to generate the image.\n")
		}
	case "codex":
		sb.WriteString("- Use your built-in native image generation tool (`imagegen` / `image_generation`) to generate or edit the image.\n")
	default:
		sb.WriteString("- Use your built-in image generation / editing tool to create a real raster image.\n")
	}

	sb.WriteString("- Do NOT draw SVG, HTML, Canvas, matplotlib, PIL, or code-rendered graphics as a substitute.\n")
	fmt.Fprintf(&sb, "- Save or copy the final generated image to exact path: %s\n", outPath)
	if opts.Count > 1 {
		fmt.Fprintf(&sb, "- Generate %d images and save them inside %s.\n", opts.Count, filepath.Dir(outPath))
	}
	if opts.Size != "" {
		fmt.Fprintf(&sb, "- Requested size: %s\n", strings.TrimSpace(opts.Size))
	}
	if opts.AspectRatio != "" {
		fmt.Fprintf(&sb, "- Requested aspect ratio: %s\n", strings.TrimSpace(opts.AspectRatio))
	}
	if opts.Quality != "" {
		fmt.Fprintf(&sb, "- Requested quality: %s\n", strings.TrimSpace(opts.Quality))
	}
	if len(refPaths) > 0 {
		sb.WriteString("- Reference image file path(s):\n")
		for _, p := range refPaths {
			fmt.Fprintf(&sb, "  - %s\n", p)
		}
	}
	sb.WriteString("- In your final reply, state the exact absolute path of the saved image file.\n\n")
	sb.WriteString("Prompt:\n")
	sb.WriteString(strings.TrimSpace(opts.Prompt))
	return sb.String()
}

func acpImageAutoApprove(params json.RawMessage) any {
	var payload struct {
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(params, &payload) == nil {
		for _, opt := range payload.Options {
			if opt.OptionID != "" && (opt.Kind == "allow_once" || opt.Kind == "allow_always") {
				return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": opt.OptionID}}
			}
		}
		for _, opt := range payload.Options {
			if opt.OptionID != "" {
				return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": opt.OptionID}}
			}
		}
	}
	return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
}

func extractACPImageUpdate(params json.RawMessage) (imgs []ImageOutput, textChunk string, toolText string) {
	var p struct {
		Update struct {
			SessionUpdate string          `json:"sessionUpdate"`
			Content       json.RawMessage `json:"content"`
			RawOutput     json.RawMessage `json:"rawOutput"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil, "", ""
	}
	switch p.Update.SessionUpdate {
	case "agent_message_chunk":
		imgs, textChunk = extractContentImagesAndText(p.Update.Content)
	case "tool_call", "tool_call_update":
		var t1, t2 string
		imgs, t1 = extractContentImagesAndText(p.Update.Content)
		if len(p.Update.RawOutput) > 0 && string(p.Update.RawOutput) != "null" {
			t2 = string(p.Update.RawOutput)
		}
		toolText = strings.TrimSpace(t1 + "\n" + t2)
	}
	return imgs, textChunk, toolText
}

func extractContentImagesAndText(raw json.RawMessage) ([]ImageOutput, string) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, ""
	}
	type block struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Data     string          `json:"data"`
		MimeType string          `json:"mimeType"`
		Content  json.RawMessage `json:"content"`
	}
	var items []block
	if err := json.Unmarshal(raw, &items); err != nil {
		var one block
		if err2 := json.Unmarshal(raw, &one); err2 != nil {
			return nil, ""
		}
		items = []block{one}
	}
	var imgs []ImageOutput
	var texts []string
	for _, item := range items {
		if item.Text != "" {
			texts = append(texts, item.Text)
		}
		if item.Type == "image" && item.Data != "" {
			if decoded, err := base64.StdEncoding.DecodeString(item.Data); err == nil {
				if mime := detectRasterImageMime(decoded); mime != "" {
					imgs = append(imgs, ImageOutput{Data: decoded, MimeType: mime})
				}
			}
		}
		if len(item.Content) > 0 && string(item.Content) != "null" {
			subImgs, subText := extractContentImagesAndText(item.Content)
			imgs = append(imgs, subImgs...)
			if subText != "" {
				texts = append(texts, subText)
			}
		}
	}
	return imgs, strings.Join(texts, "")
}

var absImagePathRe = regexp.MustCompile(`(?i)(?:file://)?((?:/|[A-Za-z]:[\\/])[^\s"'` + "`" + `<>()\[\]]+\.(?:png|jpe?g|webp|gif))`)

func collectGeneratedImages(
	tmpDir, outPath string,
	refPaths map[string]bool,
	startTime time.Time,
	inlineImgs []ImageOutput,
	combinedText string,
) ([]ImageOutput, int) {
	seenHash := make(map[[32]byte]bool)
	var out []ImageOutput
	totalBytes := 0

	addBytes := func(raw []byte) {
		if len(raw) == 0 || len(raw) > maxACPImageFileBytes {
			return
		}
		mime := detectRasterImageMime(raw)
		if mime == "" {
			return
		}
		sum := sha256.Sum256(raw)
		if seenHash[sum] {
			return
		}
		seenHash[sum] = true
		out = append(out, ImageOutput{Data: raw, MimeType: mime})
		totalBytes += len(raw)
	}

	tryFile := func(path string, checkModTime bool) {
		clean := filepath.Clean(path)
		if refPaths[clean] {
			return
		}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxACPImageFileBytes {
			return
		}
		if checkModTime && info.ModTime().Before(startTime.Add(-2*time.Second)) {
			return
		}
		raw, err := os.ReadFile(clean)
		if err != nil {
			return
		}
		addBytes(raw)
	}

	// 1. Exact requested output path first.
	tryFile(outPath, false)

	// 2. Any other raster image written inside our isolated tmpDir (excluding ref-* inputs).
	var tmpFiles []string
	_ = filepath.WalkDir(tmpDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if refPaths[filepath.Clean(p)] || filepath.Clean(p) == filepath.Clean(outPath) {
			return nil
		}
		tmpFiles = append(tmpFiles, p)
		return nil
	})
	sort.Strings(tmpFiles)
	for _, p := range tmpFiles {
		tryFile(p, false)
	}

	// 3. Inline image blocks emitted directly over ACP.
	for _, img := range inlineImgs {
		addBytes(img.Data)
	}

	// 4. Fallback: absolute raster image paths saved outside tmpDir (e.g. agent artifact dir)
	// and reported in tool outputs or assistant text after prompt start.
	if len(out) == 0 && strings.TrimSpace(combinedText) != "" {
		matches := absImagePathRe.FindAllStringSubmatch(combinedText, 16)
		for _, m := range matches {
			if len(m) < 2 {
				continue
			}
			cand := strings.TrimRight(m[1], ".,;:!?")
			tryFile(cand, true)
		}
	}

	return out, totalBytes
}

func detectRasterImageMime(raw []byte) string {
	switch {
	case len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF:
		return "image/jpeg"
	case len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")):
		return "image/webp"
	case len(raw) >= 6 && (bytes.Equal(raw[:6], []byte("GIF87a")) || bytes.Equal(raw[:6], []byte("GIF89a"))):
		return "image/gif"
	default:
		return ""
	}
}

func normalizeImageMime(mime string, raw []byte) string {
	if detected := detectRasterImageMime(raw); detected != "" {
		return detected
	}
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/jpeg", "image/jpg":
		return "image/jpeg"
	case "image/webp":
		return "image/webp"
	case "image/gif":
		return "image/gif"
	default:
		return "image/png"
	}
}

func extFromImageMime(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".png"
	}
}
