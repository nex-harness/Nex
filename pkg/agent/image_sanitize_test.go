package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/nex-harness/nex/pkg/ai"
)

func testValidPNGB64(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func testValidJPEGB64(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func testValidWebPB64() string {
	buf := make([]byte, 30)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 22)
	copy(buf[8:12], "WEBP")
	copy(buf[12:16], "VP8 ")
	binary.LittleEndian.PutUint32(buf[16:20], 10)
	buf[20] = 0x10
	buf[23], buf[24], buf[25] = 0x9d, 0x01, 0x2a
	binary.LittleEndian.PutUint16(buf[26:28], 2)
	binary.LittleEndian.PutUint16(buf[28:30], 2)
	return base64.StdEncoding.EncodeToString(buf)
}

func TestSanitizeInvalidImages(t *testing.T) {
	pngB64 := testValidPNGB64(t)
	jpgB64 := testValidJPEGB64(t)
	htmlB64 := base64.StdEncoding.EncodeToString([]byte("<!doctype html><html><body>404</body></html>"))

	msgs := []ai.Message{
		ai.NewUserTextMessage("inspect images"),
		ai.NewToolResultMessage("c1", "read", "Read image good.png (image/png, 80 bytes)", false, ai.ImageBase64Block("image/png", pngB64)),
		ai.NewToolResultMessage("c2", "read", "Read image fake.png (image/png, 48303 bytes)", false, ai.ImageBase64Block("image/png", htmlB64)),
		ai.NewToolResultMessage("c3", "read", "Read image mislabeled.png (image/png, 200 bytes)", false, ai.ImageBase64Block("image/png", jpgB64)),
	}

	sanitized, removed := SanitizeInvalidImages(msgs)
	if removed != 1 {
		t.Fatalf("expected 1 invalid image removed, got %d", removed)
	}

	// Good PNG remains intact.
	if len(sanitized[1].Content) != 2 || sanitized[1].Content[1].Type != ai.BlockImage || sanitized[1].Content[1].MimeType != "image/png" {
		t.Fatalf("expected valid PNG preserved, got %+v", sanitized[1].Content)
	}

	// Poisoned HTML .png is replaced with text placeholder.
	for _, b := range sanitized[2].Content {
		if b.Type == ai.BlockImage {
			t.Fatalf("expected poisoned HTML image block removed, got %+v", sanitized[2].Content)
		}
	}
	if !strings.Contains(sanitized[2].PlainText(), "Invalid or unsupported image omitted") {
		t.Fatalf("expected omission placeholder in tool text, got %q", sanitized[2].PlainText())
	}

	// Mislabeled JPEG is normalized to image/jpeg.
	if len(sanitized[3].Content) != 2 || sanitized[3].Content[1].Type != ai.BlockImage || sanitized[3].Content[1].MimeType != "image/jpeg" {
		t.Fatalf("expected mislabeled JPEG normalized to image/jpeg, got %+v", sanitized[3].Content)
	}
}

func TestIsUnsupportedImageError(t *testing.T) {
	deepseekErr := errors.New(`ai: responses API HTTP 400: {"error":{"message":"DeepSeek: input[307].output[1]: You have uploaded an unsupported image. Please make sure your image is valid and in a supported image format. (request_id: 1c342f2f-578a-447b-9c2a-9e5741b41cc5) (HTTP 400, invalid_request_error)","type":"invalid_request_error","param":null,"code":"invalid_request_error"}}`)
	if !IsUnsupportedImageError(deepseekErr) {
		t.Fatalf("expected DeepSeek unsupported image error to be classified")
	}
	if IsRetryableProviderError(deepseekErr) {
		t.Fatalf("unsupported image HTTP 400 must not be classified as blind transient retry")
	}

	positives := []string{
		"HTTP 400: Could not process image",
		"HTTP 400: image_parse_error: invalid image",
		"HTTP 400: model does not support vision",
		"HTTP 400: input_image is not supported by this model",
		"HTTP 400: image exceeds 5 MB maximum",
	}
	for _, s := range positives {
		if !IsUnsupportedImageError(errors.New(s)) {
			t.Fatalf("expected IsUnsupportedImageError(%q) == true", s)
		}
	}

	negatives := []string{
		"HTTP 401: invalid_api_key",
		"HTTP 429: rate limit exceeded",
		"HTTP 400: maximum context length exceeded",
		"HTTP 500: internal server error",
	}
	for _, s := range negatives {
		if IsUnsupportedImageError(errors.New(s)) {
			t.Fatalf("expected IsUnsupportedImageError(%q) == false", s)
		}
	}
}

type imageInspectProvider struct {
	reqs      []*ai.StreamRequest
	failMatch func(req *ai.StreamRequest) error
	reply     string
}

func (p *imageInspectProvider) Driver() ai.Driver { return ai.DriverOpenAIResponses }

func (p *imageInspectProvider) Stream(_ context.Context, req *ai.StreamRequest) (<-chan ai.StreamEvent, error) {
	p.reqs = append(p.reqs, req)
	if p.failMatch != nil {
		if err := p.failMatch(req); err != nil {
			return nil, err
		}
	}
	ch := make(chan ai.StreamEvent, 2)
	msg := &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock(p.reply)}}
	ch <- ai.StreamEvent{Type: ai.StreamEventTextDelta, TextDelta: p.reply}
	ch <- ai.StreamEvent{Type: ai.StreamEventDone, Message: msg, StopReason: ai.StopReasonEndTurn}
	close(ch)
	return ch, nil
}

func TestLoopHealsPoisonedHistoricalImageBeforeFirstRequest(t *testing.T) {
	htmlB64 := base64.StdEncoding.EncodeToString([]byte("<!doctype html><html><body>SPA 404</body></html>"))
	prov := &imageInspectProvider{
		reply: "recovered cleanly",
		failMatch: func(req *ai.StreamRequest) error {
			if HasImageBlocks(req.Messages, false) {
				return errors.New(`ai: responses API HTTP 400: {"error":{"message":"DeepSeek: input[307].output[1]: You have uploaded an unsupported image."}}`)
			}
			return nil
		},
	}

	loop := NewLoop(LoopConfig{
		Provider: prov,
		Model:    "auto/deepseek-flash",
	}, []ai.Message{
		ai.NewUserTextMessage("check schematic"),
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("c1", "read", []byte(`{"file_path":"/tmp/v821img/fake.png"}`))}},
		ai.NewToolResultMessage("c1", "read", "Read image /tmp/v821img/fake.png (image/png, 48303 bytes)", false, ai.ImageBase64Block("image/png", htmlB64)),
	})

	uMsg := ai.NewUserTextMessage("继续")
	msg, err := loop.Run(context.Background(), &uMsg)
	if err != nil {
		t.Fatalf("expected poisoned history to heal automatically, got err: %v", err)
	}
	if msg == nil || msg.PlainText() != "recovered cleanly" {
		t.Fatalf("unexpected reply: %+v", msg)
	}
	if len(prov.reqs) != 1 {
		t.Fatalf("expected pre-flight sanitizer to fix request before first call (1 request), got %d requests", len(prov.reqs))
	}
}

func TestLoopRecoversFromUpstreamUnsupportedImageTwoStage(t *testing.T) {
	pngB64 := testValidPNGB64(t)
	webpB64 := testValidWebPB64()
	deepseekImgErr := errors.New(`ai: responses API HTTP 400: {"error":{"message":"DeepSeek: input[5].output[1]: You have uploaded an unsupported image."}}`)

	// Case 1: Provider rejects WebP tool image, accepts user PNG -> stage 1 strips tool images and preserves user PNG.
	prov1 := &imageInspectProvider{
		reply: "ok with user png",
		failMatch: func(req *ai.StreamRequest) error {
			for _, m := range req.Messages {
				for _, b := range m.Content {
					if b.Type == ai.BlockImage && b.MimeType == "image/webp" {
						return deepseekImgErr
					}
				}
			}
			return nil
		},
	}
	loop1 := NewLoop(LoopConfig{
		Provider: prov1,
		Model:    "auto/deepseek-flash",
	}, []ai.Message{
		{Role: ai.RoleUser, Content: []ai.ContentBlock{ai.TextBlock("my photo"), ai.ImageBase64Block("image/png", pngB64)}},
		{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("c1", "read", []byte(`{"file_path":"a.webp"}`))}},
		ai.NewToolResultMessage("c1", "read", "Read image a.webp (image/webp, 30 bytes)", false, ai.ImageBase64Block("image/webp", webpB64)),
	})
	uMsg1 := ai.NewUserTextMessage("continue")
	msg1, err := loop1.Run(context.Background(), &uMsg1)
	if err != nil || msg1 == nil || msg1.PlainText() != "ok with user png" {
		t.Fatalf("stage 1 recovery failed: msg=%+v err=%v", msg1, err)
	}
	if len(prov1.reqs) != 2 {
		t.Fatalf("expected 2 requests (initial + stage-1 retry), got %d", len(prov1.reqs))
	}
	if HasImageBlocks(prov1.reqs[1].Messages, true) {
		t.Fatalf("expected tool images stripped on stage-1 retry")
	}
	if !HasImageBlocks(prov1.reqs[1].Messages, false) {
		t.Fatalf("expected user PNG attachment preserved on stage-1 retry")
	}

	// Case 2: Text-only provider rejects ALL images -> escalates to stage 2 and succeeds.
	prov2 := &imageInspectProvider{
		reply: "ok text only",
		failMatch: func(req *ai.StreamRequest) error {
			if HasImageBlocks(req.Messages, false) {
				return errors.New("HTTP 400: model does not support vision")
			}
			return nil
		},
	}
	loop2 := NewLoop(LoopConfig{
		Provider: prov2,
		Model:    "text-only-model",
	}, []ai.Message{
		{Role: ai.RoleUser, Content: []ai.ContentBlock{ai.TextBlock("my photo"), ai.ImageBase64Block("image/png", pngB64)}},
	})
	uMsg2 := ai.NewUserTextMessage("describe")
	msg2, err := loop2.Run(context.Background(), &uMsg2)
	if err != nil || msg2 == nil || msg2.PlainText() != "ok text only" {
		t.Fatalf("stage 2 recovery failed: msg=%+v err=%v", msg2, err)
	}
	if len(prov2.reqs) != 2 {
		t.Fatalf("expected 2 requests (initial + stage-2 retry), got %d", len(prov2.reqs))
	}
	if HasImageBlocks(prov2.reqs[1].Messages, false) {
		t.Fatalf("expected all images stripped on stage-2 retry")
	}

	// Case 3: Request has NO images -> never retries on image error.
	prov3 := &imageInspectProvider{
		failMatch: func(_ *ai.StreamRequest) error {
			return deepseekImgErr
		},
	}
	loop3 := NewLoop(LoopConfig{Provider: prov3, Model: "auto/deepseek-flash"}, nil)
	uMsg3 := ai.NewUserTextMessage("hello")
	if _, err := loop3.Run(context.Background(), &uMsg3); err == nil {
		t.Fatalf("expected error when no images exist to strip")
	}
	if len(prov3.reqs) != 1 {
		t.Fatalf("expected 1 attempt when request had no images, got %d", len(prov3.reqs))
	}
}
