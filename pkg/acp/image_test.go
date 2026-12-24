package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var minimalTestPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
	0xDE,
}

func TestACPImageModelHelpers(t *testing.T) {
	if !SupportsBuiltinImageGen("agy") || !SupportsBuiltinImageGen("grok") || !SupportsBuiltinImageGen("codex") {
		t.Fatalf("expected agy/grok/codex to support built-in image generation")
	}
	if SupportsBuiltinImageGen("claude") || SupportsBuiltinImageGen("custom-agent") {
		t.Fatalf("expected claude and custom agents to default to opt-in")
	}
	if got := ImageModelID("AGY"); got != "acp:agy" {
		t.Fatalf("ImageModelID mismatch: got %q", got)
	}
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"acp:agy", "agy", true},
		{"ACP:grok", "grok", true},
		{"acp:codex::default", "codex", true},
		{"acp:agy/nano-banana", "agy", true},
		{"acp:my-custom", "my-custom", true},
		{"gpt-image-1", "", false},
		{"acp:", "", false},
		{"acp:bad space", "", false},
	} {
		got, ok := AgentFromImageModel(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("AgentFromImageModel(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func makeFakeACPImageCmd(t *testing.T, behavior, externalOutPath string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	script := filepath.Join(t.TempDir(), "fake-acp-img.sh")
	body := fmt.Sprintf("#!/bin/sh\nexport ACP_IMAGE_TEST_BEHAVIOR=%q\nexport ACP_IMAGE_TEST_EXT_OUT=%q\nexec %q -test.run=^TestACPImageHelperProcess$ -test.paniconexit0=false\n",
		behavior, externalOutPath, exe)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write fake script: %v", err)
	}
	return script
}

func TestACPImageHelperProcess(t *testing.T) {
	behavior := os.Getenv("ACP_IMAGE_TEST_BEHAVIOR")
	if behavior == "" {
		return
	}
	defer os.Exit(0)

	extOut := os.Getenv("ACP_IMAGE_TEST_EXT_OUT")
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64*1024), maxFrame)
	emit := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}

	var cwd string
	for in.Scan() {
		var req rpcFrame
		if json.Unmarshal(in.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			emit(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "fake-img", "version": "1.0"},
					"agentCapabilities": map[string]any{
						"promptCapabilities": map[string]any{"image": true},
					},
				},
			})
		case "session/new":
			var p struct {
				Cwd        string `json:"cwd"`
				MCPServers []any  `json:"mcpServers"`
			}
			_ = json.Unmarshal(req.Params, &p)
			cwd = p.Cwd
			if len(p.MCPServers) != 0 {
				emit(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32602, "message": "expected zero mcpServers"},
				})
				continue
			}
			emit(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"sessionId": "sess_img_1"},
			})
		case "session/prompt":
			var p struct {
				Prompt []map[string]any `json:"prompt"`
			}
			_ = json.Unmarshal(req.Params, &p)

			switch behavior {
			case "write_output_with_approval":
				// Ask for permission first to ensure GenerateImage auto-approves.
				emit(map[string]any{
					"jsonrpc": "2.0",
					"id":      99,
					"method":  "session/request_permission",
					"params": map[string]any{
						"sessionId": "sess_img_1",
						"toolCall":  map[string]any{"toolCallId": "tc1", "title": "image_gen"},
						"options": []map[string]any{
							{"optionId": "allow_1", "name": "Allow once", "kind": "allow_once"},
						},
					},
				})
				// Wait for permission response.
				if !in.Scan() {
					return
				}
				var permResp rpcFrame
				if json.Unmarshal(in.Bytes(), &permResp) != nil || !strings.Contains(string(permResp.Result), "allow_1") {
					emit(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"error":   map[string]any{"code": -32001, "message": "permission was not auto-approved"},
					})
					continue
				}
				// Verify reference image was materialized AND passed inline.
				if _, err := os.Stat(filepath.Join(cwd, "ref-1.png")); err != nil {
					emit(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"error":   map[string]any{"code": -32002, "message": "missing ref-1.png"},
					})
					continue
				}
				hasInlineRef := false
				for _, blk := range p.Prompt {
					if blk["type"] == "image" {
						hasInlineRef = true
					}
				}
				if !hasInlineRef {
					emit(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"error":   map[string]any{"code": -32003, "message": "missing inline reference image block"},
					})
					continue
				}
				_ = os.WriteFile(filepath.Join(cwd, "output.png"), minimalTestPNG, 0o600)
				emit(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess_img_1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "Saved to output.png"},
						},
					},
				})
			case "inline_only":
				emit(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess_img_1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content": map[string]any{
								"type":     "image",
								"mimeType": "image/png",
								"data":     base64.StdEncoding.EncodeToString(minimalTestPNG),
							},
						},
					},
				})
			case "external_path":
				_ = os.WriteFile(extOut, minimalTestPNG, 0o600)
				emit(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess_img_1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "Generated image at `" + extOut + "`."},
						},
					},
				})
			case "svg_only":
				_ = os.WriteFile(filepath.Join(cwd, "output.png"), []byte("<svg><rect/></svg>"), 0o600)
				emit(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sess_img_1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "Wrote SVG"},
						},
					},
				})
			}

			emit(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
		}
	}
}

func TestGenerateImageOverACP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	t.Run("writes output.png with auto-approval and reference image", func(t *testing.T) {
		cmd := makeFakeACPImageCmd(t, "write_output_with_approval", "")
		res, err := GenerateImage(ctx, ImageGenOptions{
			AgentID:   "agy",
			Command:   cmd,
			Prompt:    "Turn the icon red",
			RefImages: []ImageInput{{Data: minimalTestPNG, MimeType: "image/png"}},
		})
		if err != nil {
			t.Fatalf("GenerateImage err: %v", err)
		}
		if len(res.Images) != 1 || res.Images[0].MimeType != "image/png" || !bytes.Equal(res.Images[0].Data, minimalTestPNG) {
			t.Fatalf("unexpected images: %+v", res.Images)
		}
	})

	t.Run("collects inline ACP image block", func(t *testing.T) {
		cmd := makeFakeACPImageCmd(t, "inline_only", "")
		res, err := GenerateImage(ctx, ImageGenOptions{
			AgentID: "grok",
			Command: cmd,
			Prompt:  "Draw a sunset",
		})
		if err != nil {
			t.Fatalf("GenerateImage err: %v", err)
		}
		if len(res.Images) != 1 || !bytes.Equal(res.Images[0].Data, minimalTestPNG) {
			t.Fatalf("unexpected inline images: %+v", res.Images)
		}
	})

	t.Run("collects newly created external artifact path from assistant text", func(t *testing.T) {
		extPath := filepath.Join(t.TempDir(), "nano-banana-out.png")
		cmd := makeFakeACPImageCmd(t, "external_path", extPath)
		res, err := GenerateImage(ctx, ImageGenOptions{
			AgentID: "agy",
			Command: cmd,
			Prompt:  "Draw a cat",
		})
		if err != nil {
			t.Fatalf("GenerateImage err: %v", err)
		}
		if len(res.Images) != 1 || !bytes.Equal(res.Images[0].Data, minimalTestPNG) {
			t.Fatalf("unexpected external path images: %+v", res.Images)
		}
	})

	t.Run("rejects non-raster SVG masquerading as output.png", func(t *testing.T) {
		cmd := makeFakeACPImageCmd(t, "svg_only", "")
		if _, err := GenerateImage(ctx, ImageGenOptions{
			AgentID: "codex",
			Command: cmd,
			Prompt:  "Draw a logo",
		}); err == nil {
			t.Fatalf("expected error when agent only wrote SVG bytes")
		}
	})
}
