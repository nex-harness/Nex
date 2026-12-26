package ai

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
)

// DetectImageMIME inspects magic bytes to identify a supported raster image MIME type
// (PNG, JPEG, GIF, or WebP). Unlike extension-based lookups, it never trusts filenames.
func DetectImageMIME(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	default:
		return ""
	}
}

// ValidateImageBytes verifies that data has both a supported image signature and a
// structurally valid image header with non-zero dimensions. It returns the sniffed MIME type.
func ValidateImageBytes(data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("empty image data")
	}
	mime := DetectImageMIME(data)
	if mime == "" {
		return "", errors.New("unrecognized or unsupported image format")
	}
	switch mime {
	case "image/png":
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return "", fmt.Errorf("invalid PNG image: %w", err)
		}
		if cfg.Width <= 0 || cfg.Height <= 0 {
			return "", errors.New("invalid PNG dimensions")
		}
	case "image/jpeg":
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return "", fmt.Errorf("invalid JPEG image: %w", err)
		}
		if cfg.Width <= 0 || cfg.Height <= 0 {
			return "", errors.New("invalid JPEG dimensions")
		}
	case "image/gif":
		cfg, err := gif.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return "", fmt.Errorf("invalid GIF image: %w", err)
		}
		if cfg.Width <= 0 || cfg.Height <= 0 {
			return "", errors.New("invalid GIF dimensions")
		}
	case "image/webp":
		if err := validateWebPHeader(data); err != nil {
			return "", err
		}
	}
	return mime, nil
}

func validateWebPHeader(data []byte) error {
	if len(data) < 20 {
		return errors.New("invalid WebP image: truncated header")
	}
	fourcc := string(data[12:16])
	chunkSize := binary.LittleEndian.Uint32(data[16:20])
	switch fourcc {
	case "VP8 ":
		if len(data) < 30 || chunkSize < 10 {
			return errors.New("invalid WebP image: truncated VP8 frame header")
		}
		// Bit 0 of the 3-byte frame tag must be 0 for a keyframe, followed by 0x9d 0x01 0x2a.
		if (data[20]&0x01) != 0 || data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return errors.New("invalid WebP image: invalid VP8 keyframe signature")
		}
		w := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
		if w <= 0 || h <= 0 {
			return errors.New("invalid WebP dimensions")
		}
		return nil
	case "VP8L":
		if len(data) < 25 || chunkSize < 5 {
			return errors.New("invalid WebP image: truncated VP8L header")
		}
		if data[20] != 0x2f {
			return errors.New("invalid WebP image: invalid VP8L signature")
		}
		return nil
	case "VP8X":
		if len(data) < 30 || chunkSize < 10 {
			return errors.New("invalid WebP image: truncated VP8X header")
		}
		return nil
	default:
		return fmt.Errorf("invalid WebP image: unsupported chunk %q", fourcc)
	}
}

// ValidateImageBlock validates a BlockImage ContentBlock and returns its canonical MIME type
// and (for data: URLs) normalized URL. Non-image blocks return ("", "", nil).
func ValidateImageBlock(b ContentBlock) (normalizedMime string, normalizedURL string, err error) {
	if b.Type != BlockImage {
		return "", "", nil
	}
	if b.DataB64 != "" {
		raw, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(b.DataB64))
		if decErr != nil {
			return "", "", fmt.Errorf("invalid base64 image data: %w", decErr)
		}
		mime, vErr := ValidateImageBytes(raw)
		if vErr != nil {
			return "", "", vErr
		}
		return mime, b.ImageURL, nil
	}

	u := strings.TrimSpace(b.ImageURL)
	if u == "" {
		return "", "", errors.New("empty image block")
	}
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "data:") {
		idx := strings.Index(lower, ";base64,")
		if idx <= len("data:") {
			return "", "", errors.New("malformed data URL image")
		}
		payload := strings.TrimSpace(u[idx+len(";base64,"):])
		raw, decErr := base64.StdEncoding.DecodeString(payload)
		if decErr != nil {
			return "", "", fmt.Errorf("invalid base64 data URL image: %w", decErr)
		}
		mime, vErr := ValidateImageBytes(raw)
		if vErr != nil {
			return "", "", vErr
		}
		return mime, fmt.Sprintf("data:%s;base64,%s", mime, payload), nil
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return b.MimeType, u, nil
	}
	return "", "", errors.New("unsupported image_url scheme")
}
