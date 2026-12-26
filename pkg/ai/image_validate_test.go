package ai

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestGIF(t *testing.T) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatalf("gif.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestWebPVP8() []byte {
	// Minimal valid RIFF/WEBP VP8 keyframe header (30 bytes, 2x2).
	buf := make([]byte, 30)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 22)
	copy(buf[8:12], "WEBP")
	copy(buf[12:16], "VP8 ")
	binary.LittleEndian.PutUint32(buf[16:20], 10)
	buf[20] = 0x10 // keyframe bit (bit 0) = 0
	buf[23], buf[24], buf[25] = 0x9d, 0x01, 0x2a
	binary.LittleEndian.PutUint16(buf[26:28], 2)
	binary.LittleEndian.PutUint16(buf[28:30], 2)
	return buf
}

func makeTestWebPVP8L() []byte {
	buf := make([]byte, 25)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 17)
	copy(buf[8:12], "WEBP")
	copy(buf[12:16], "VP8L")
	binary.LittleEndian.PutUint32(buf[16:20], 5)
	buf[20] = 0x2f
	return buf
}

func TestValidateImageBytes(t *testing.T) {
	cases := []struct {
		name     string
		data     []byte
		wantMime string
		wantErr  bool
	}{
		{"valid png", makeTestPNG(t), "image/png", false},
		{"valid jpeg", makeTestJPEG(t), "image/jpeg", false},
		{"valid gif", makeTestGIF(t), "image/gif", false},
		{"valid webp vp8", makeTestWebPVP8(), "image/webp", false},
		{"valid webp vp8l", makeTestWebPVP8L(), "image/webp", false},
		{"empty", nil, "", true},
		{"html disguised as png", []byte("<!doctype html><html><body>404 Not Found</body></html>"), "", true},
		{"truncated png signature only", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d}, "", true},
		{"truncated jpeg signature only", []byte{0xff, 0xd8, 0xff, 0xe0, 0x00}, "", true},
		{"truncated webp", []byte("RIFF\x10\x00\x00\x00WEBP"), "", true},
		{"bad webp chunk", []byte("RIFF\x20\x00\x00\x00WEBPJUNK\x0a\x00\x00\x000123456789"), "", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mime, err := ValidateImageBytes(tc.data)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got mime=%q", mime)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if mime != tc.wantMime {
				t.Fatalf("got mime %q, want %q", mime, tc.wantMime)
			}
		})
	}
}

func TestValidateImageBlock(t *testing.T) {
	pngB64 := base64.StdEncoding.EncodeToString(makeTestPNG(t))
	jpegB64 := base64.StdEncoding.EncodeToString(makeTestJPEG(t))
	htmlB64 := base64.StdEncoding.EncodeToString([]byte("<!doctype html><html>404</html>"))

	// Valid PNG block passes unchanged.
	mime, _, err := ValidateImageBlock(ImageBase64Block("image/png", pngB64))
	if err != nil || mime != "image/png" {
		t.Fatalf("valid png failed: mime=%q err=%v", mime, err)
	}

	// Mismatched MIME (JPEG bytes labeled image/png) is normalized to image/jpeg.
	mime, _, err = ValidateImageBlock(ImageBase64Block("image/png", jpegB64))
	if err != nil || mime != "image/jpeg" {
		t.Fatalf("expected normalized image/jpeg, got mime=%q err=%v", mime, err)
	}

	// HTML bytes labeled as image/png must be rejected.
	if _, _, err := ValidateImageBlock(ImageBase64Block("image/png", htmlB64)); err == nil {
		t.Fatalf("expected error for HTML disguised as image/png")
	}

	// Invalid base64 must be rejected.
	if _, _, err := ValidateImageBlock(ImageBase64Block("image/png", "not-valid-base64!!!")); err == nil {
		t.Fatalf("expected error for invalid base64")
	}

	// Data URL with mismatched MIME gets normalized.
	mime, url, err := ValidateImageBlock(ContentBlock{Type: BlockImage, ImageURL: "data:image/png;base64," + jpegB64})
	if err != nil || mime != "image/jpeg" || url != "data:image/jpeg;base64,"+jpegB64 {
		t.Fatalf("expected normalized data URL, got mime=%q url=%q err=%v", mime, url, err)
	}

	// Data URL with HTML gets rejected.
	if _, _, err := ValidateImageBlock(ContentBlock{Type: BlockImage, ImageURL: "data:image/png;base64," + htmlB64}); err == nil {
		t.Fatalf("expected error for HTML data URL")
	}

	// HTTPS remote URL passes through.
	mime, url, err = ValidateImageBlock(ContentBlock{Type: BlockImage, MimeType: "image/png", ImageURL: "https://example.com/a.png"})
	if err != nil || url != "https://example.com/a.png" {
		t.Fatalf("expected https URL to pass, got mime=%q url=%q err=%v", mime, url, err)
	}

	// Unsupported scheme or empty block is rejected.
	if _, _, err := ValidateImageBlock(ContentBlock{Type: BlockImage, ImageURL: "file:///tmp/a.png"}); err == nil {
		t.Fatalf("expected error for file:// URL")
	}
	if _, _, err := ValidateImageBlock(ContentBlock{Type: BlockImage}); err == nil {
		t.Fatalf("expected error for empty image block")
	}
}
