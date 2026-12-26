package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
)

func makeValidPNGBytes(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: r, G: g, B: b, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type stubImageProvider struct {
	lastReq *ai.ImageRequest
	resp    *ai.ImageResponse
}

func (s *stubImageProvider) GenerateImages(_ context.Context, req *ai.ImageRequest) (*ai.ImageResponse, error) {
	s.lastReq = req
	return s.resp, nil
}

func TestGenerateImageToolSavesAndReturnsInlineBlock(t *testing.T) {
	dir := t.TempDir()
	refPNG := makeValidPNGBytes(t, 10, 20, 30)
	refPath := filepath.Join(dir, "ref.png")
	if err := os.WriteFile(refPath, refPNG, 0o600); err != nil {
		t.Fatal(err)
	}

	outPNG := makeValidPNGBytes(t, 200, 50, 10)
	outImgB64 := base64.StdEncoding.EncodeToString(outPNG)
	stub := &stubImageProvider{
		resp: &ai.ImageResponse{
			Provider:   "openrouter",
			Model:      "google/gemini-2.5-flash-image",
			StopReason: "stop",
			Output: []ai.ContentBlock{
				ai.ImageBase64Block("image/png", outImgB64),
				ai.TextBlock("Done!"),
			},
		},
	}

	tool := NewGenerateImageTool(func(_ context.Context, requested string) (ai.ImageProvider, string, error) {
		if requested != "" {
			return stub, requested, nil
		}
		return stub, "google/gemini-2.5-flash-image", nil
	})

	args, _ := json.Marshal(map[string]any{
		"prompt":           "A red fox in the snow",
		"reference_images": []string{"ref.png"},
		"save_path":        "out/fox.png",
		"aspect_ratio":     "16:9",
	})
	res, err := tool.Execute(context.Background(), dir, args, nil)
	if err != nil {
		t.Fatalf("Execute err: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", res.Output)
	}
	if len(res.ExtraBlocks) != 1 || res.ExtraBlocks[0].Type != ai.BlockImage || res.ExtraBlocks[0].DataB64 != outImgB64 {
		t.Fatalf("expected 1 inline image block, got %+v", res.ExtraBlocks)
	}
	if len(stub.lastReq.Input) != 2 || stub.lastReq.Input[1].Type != ai.BlockImage {
		t.Fatalf("expected text + reference image input, got %+v", stub.lastReq.Input)
	}

	savedPath := filepath.Join(dir, "out", "fox.png")
	data, readErr := os.ReadFile(savedPath)
	if readErr != nil {
		t.Fatalf("expected saved file at %s: %v", savedPath, readErr)
	}
	if !bytes.Equal(data, outPNG) {
		t.Fatalf("unexpected saved bytes: got %d bytes, want %d bytes", len(data), len(outPNG))
	}
	if !strings.Contains(res.Output, savedPath) {
		t.Fatalf("expected output to mention saved path, got: %s", res.Output)
	}

	// Invalid reference image (HTML saved as .png) must be rejected cleanly
	badRef := filepath.Join(dir, "bad_ref.png")
	if err := os.WriteFile(badRef, []byte("<!doctype html><html>404</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	badArgs, _ := json.Marshal(map[string]any{
		"prompt":           "edit this",
		"reference_images": []string{"bad_ref.png"},
	})
	badRes, err := tool.Execute(context.Background(), dir, badArgs, nil)
	if err != nil || !badRes.IsError || !strings.Contains(badRes.Output, "invalid reference image") {
		t.Fatalf("expected invalid reference image error, got err=%v res=%+v", err, badRes)
	}
}

func TestGenerateImageToolDefinitionListsModelsAndDefault(t *testing.T) {
	tool := NewGenerateImageToolWithModels(nil, []ImageModelOption{
		{ID: "google/gemini-2.5-flash-image", Provider: "OpenRouter", Default: true},
		{ID: "gpt-image-1", Provider: "OpenAI"},
		{ID: "acp:agy", Provider: "Antigravity (Nano Banana)", Description: "Antigravity built-in Nano Banana image generation & editing (ACP)"},
	})
	def := tool.Definition()
	for _, want := range []string{
		"`google/gemini-2.5-flash-image` (default)",
		"`gpt-image-1`",
		"`acp:agy`",
		"Nano Banana",
	} {
		if !strings.Contains(def.Description, want) {
			t.Fatalf("expected description to contain %q, got:\n%s", want, def.Description)
		}
	}
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(def.InputSchema, &schema); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	modelDesc := schema.Properties["model"].Description
	if !strings.Contains(modelDesc, "google/gemini-2.5-flash-image") || !strings.Contains(modelDesc, "acp:agy") {
		t.Fatalf("expected model param description to list available models, got %q", modelDesc)
	}
}
