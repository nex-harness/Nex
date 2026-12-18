package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/store"
)

func TestLLMProxyForwardsAndSanitizesAttributionHeaders(t *testing.T) {
	ctx := context.Background()

	var mu sync.Mutex
	var captured []http.Header

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		captured = append(captured, r.Header.Clone())
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"))
	}))
	defer upstream.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv, err := New(Config{
		Store:      st,
		HTTPClient: upstream.Client(),
		StaticFS:   fstest.MapFS{"index.html": {Data: []byte("ok")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Normal server_proxy provider
	if err := st.UpsertProvider(ctx, store.ProviderRecord{
		ID:        "openai",
		Name:      "MP",
		Driver:    ai.DriverOpenAIResponses,
		BaseURL:   upstream.URL + "/v1",
		APIKey:    "sk-server-secret",
		ProxyMode: "server_proxy",
		Enabled:   true,
	}); err != nil {
		t.Fatal(err)
	}
	// Provider with explicit static ExtraHeaders override
	if err := st.UpsertProvider(ctx, store.ProviderRecord{
		ID:        "openai_static",
		Name:      "StaticOverride",
		Driver:    ai.DriverOpenAIResponses,
		BaseURL:   upstream.URL + "/v1",
		APIKey:    "sk-server-secret",
		ProxyMode: "server_proxy",
		Enabled:   true,
		ExtraHeaders: map[string]string{
			"x-session-id": "provider-pinned-session",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. End-to-end Runner Provider -> Server /llm-proxy -> Upstream
	prov, err := ai.NewProviderWithOptions(ai.ProviderOptions{
		Driver:     ai.DriverOpenAIResponses,
		BaseURL:    ts.URL + "/llm-proxy/openai",
		APIKey:     "runner-placeholder",
		HTTPClient: ts.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := prov.Stream(ctx, &ai.StreamRequest{
		Model:     "gpt-5",
		Messages:  []ai.Message{ai.NewUserTextMessage("hello")},
		SessionID: "sess_01d7c1e8-8a77-40b3-bbe5-05bf1473def7",
		RequestID: "req_end_to_end_1",
	})
	if err != nil {
		t.Fatalf("Stream via llm-proxy: %v", err)
	}
	for ev := range ch {
		if ev.Type == ai.StreamEventError {
			t.Fatalf("stream error: %v", ev.Err)
		}
	}

	// 2. Raw request with unstripped sess_ prefix and no X-Request-Id -> strips sess_ and generates X-Request-Id
	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/llm-proxy/openai/responses", strings.NewReader(`{}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Session-Id", "sess_raw_caller_99")
	resp2, err := ts.Client().Do(req2)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("raw proxy req2 failed: resp=%v err=%v", resp2, err)
	}
	_ = resp2.Body.Close()

	// 3. Raw request with invalid/oversized X-Session-Id and invalid X-Request-Id -> drops invalid session, regenerates valid request id
	req3, _ := http.NewRequest(http.MethodPost, ts.URL+"/llm-proxy/openai/responses", strings.NewReader(`{}`))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Session-Id", "bad session with spaces")
	req3.Header.Set("X-Request-Id", "invalid request id!")
	resp3, err := ts.Client().Do(req3)
	if err != nil || resp3.StatusCode != http.StatusOK {
		t.Fatalf("raw proxy req3 failed: resp=%v err=%v", resp3, err)
	}
	_ = resp3.Body.Close()

	// 4. Provider ExtraHeaders static override takes precedence over forwarded X-Session-Id
	req4, _ := http.NewRequest(http.MethodPost, ts.URL+"/llm-proxy/openai_static/responses", strings.NewReader(`{}`))
	req4.Header.Set("Content-Type", "application/json")
	req4.Header.Set("X-Session-Id", "sess_client_value")
	req4.Header.Set("X-Request-Id", "req_keep_4")
	resp4, err := ts.Client().Do(req4)
	if err != nil || resp4.StatusCode != http.StatusOK {
		t.Fatalf("raw proxy req4 failed: resp=%v err=%v", resp4, err)
	}
	_ = resp4.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(captured) != 4 {
		t.Fatalf("expected 4 upstream requests, got %d", len(captured))
	}

	if got := captured[0].Get(ai.HeaderSessionID); got != "01d7c1e8-8a77-40b3-bbe5-05bf1473def7" {
		t.Fatalf("req[0] upstream X-Session-Id = %q, want stripped UUID", got)
	}
	if got := captured[0].Get(ai.HeaderRequestID); got != "req_end_to_end_1" {
		t.Fatalf("req[0] upstream X-Request-Id = %q, want req_end_to_end_1", got)
	}
	if got := captured[0].Get("Authorization"); got != "Bearer sk-server-secret" {
		t.Fatalf("req[0] upstream Authorization = %q, want server secret", got)
	}

	if got := captured[1].Get(ai.HeaderSessionID); got != "raw_caller_99" {
		t.Fatalf("req[1] upstream X-Session-Id = %q, want raw_caller_99", got)
	}
	if _, err := uuid.Parse(captured[1].Get(ai.HeaderRequestID)); err != nil {
		t.Fatalf("req[1] upstream X-Request-Id = %q, want generated UUID: %v", captured[1].Get(ai.HeaderRequestID), err)
	}

	if got := captured[2].Get(ai.HeaderSessionID); got != "" {
		t.Fatalf("req[2] expected invalid X-Session-Id to be dropped, got %q", got)
	}
	if _, err := uuid.Parse(captured[2].Get(ai.HeaderRequestID)); err != nil {
		t.Fatalf("req[2] expected invalid X-Request-Id to be replaced with UUID, got %q (%v)", captured[2].Get(ai.HeaderRequestID), err)
	}

	if got := captured[3].Get(ai.HeaderSessionID); got != "provider-pinned-session" {
		t.Fatalf("req[3] upstream X-Session-Id = %q, want provider-pinned-session", got)
	}
	if got := captured[3].Get(ai.HeaderRequestID); got != "req_keep_4" {
		t.Fatalf("req[3] upstream X-Request-Id = %q, want req_keep_4", got)
	}
}

func TestServerDirectLLMCallsSendAttributionHeaders(t *testing.T) {
	var mu sync.Mutex
	var seenHeaders []http.Header

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenHeaders = append(seenHeaders, r.Header.Clone())
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer upstream.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv, err := New(Config{
		Store:      st,
		HTTPClient: upstream.Client(),
		StaticFS:   fstest.MapFS{"index.html": {Data: []byte("ok")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body := `{"driver":"openai_chat","base_url":"` + upstream.URL + `/v1","api_key":"sk-test","model_id":"gpt-5"}`
	resp, err := ts.Client().Post(ts.URL+"/api/v1/models/test", "application/json", strings.NewReader(body))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("models/test failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(seenHeaders) != 1 {
		t.Fatalf("expected 1 upstream call from models/test, got %d", len(seenHeaders))
	}
	if sid := seenHeaders[0].Get(ai.HeaderSessionID); !strings.HasPrefix(sid, "model-test-") {
		t.Fatalf("models/test X-Session-Id = %q, want prefix model-test-", sid)
	}
	if _, err := uuid.Parse(seenHeaders[0].Get(ai.HeaderRequestID)); err != nil {
		t.Fatalf("models/test X-Request-Id = %q, want valid UUID: %v", seenHeaders[0].Get(ai.HeaderRequestID), err)
	}
}
