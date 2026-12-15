package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestNewProviderWithOptionsHeadersAndProxy(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var seenProxy bool
	var seenReferer string
	var seenCustom string

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenProxy = true
		seenReferer = r.Header.Get("HTTP-Referer")
		seenCustom = r.Header.Get("X-Plugin-Test")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"proxied\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer proxySrv.Close()

	prov, err := NewProviderWithOptions(ProviderOptions{
		Driver:   DriverOpenAIChat,
		BaseURL:  "http://upstream.example.local/v1",
		APIKey:   "sk-test",
		ProxyURL: proxySrv.URL,
		ExtraHeaders: map[string]string{
			"HTTP-Referer":  "https://nex.local",
			"X-Plugin-Test": "val-42",
		},
	})
	if err != nil {
		t.Fatalf("NewProviderWithOptions: %v", err)
	}

	ch, err := prov.Stream(context.Background(), &StreamRequest{
		Model:    "gpt-test",
		Messages: []Message{{Role: RoleUser, Content: []ContentBlock{TextBlock("hi")}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var gotText string
	for ev := range ch {
		if ev.Type == StreamEventTextDelta {
			gotText += ev.TextDelta
		}
		if ev.Type == StreamEventError {
			t.Fatalf("stream error: %v", ev.Err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if !seenProxy || seenReferer != "https://nex.local" || seenCustom != "val-42" || gotText != "proxied" {
		t.Fatalf("unexpected proxy/headers result: proxy=%v ref=%q custom=%q text=%q", seenProxy, seenReferer, seenCustom, gotText)
	}

	if _, err := HTTPClientWithProxy(nil, "ftp://127.0.0.1:21"); err == nil {
		t.Fatalf("expected error for unsupported proxy scheme")
	}
}
