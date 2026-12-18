package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func TestNormalizeSessionIDHeader(t *testing.T) {
	t.Parallel()

	exact128 := strings.Repeat("a", 128)
	over128 := strings.Repeat("a", 129)

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"main_uuid", "sess_01d7c1e8-8a77-40b3-bbe5-05bf1473def7", "01d7c1e8-8a77-40b3-bbe5-05bf1473def7"},
		{"trimmed_subagent", "  sess_sub_a1b2c3d4  ", "sub_a1b2c3d4"},
		{"remote_subagent", "sess_rsub_deadbeef", "rsub_deadbeef"},
		{"side_chat", "sess_side_12345678", "side_12345678"},
		{"cron_session", "sess_cron_job1_1700000000", "cron_job1_1700000000"},
		{"already_stripped_idempotent", "01d7c1e8-8a77-40b3-bbe5-05bf1473def7", "01d7c1e8-8a77-40b3-bbe5-05bf1473def7"},
		{"bare_prefix_preserved", "sess_", "sess_"},
		{"empty", "", ""},
		{"whitespace_only", "   ", ""},
		{"invalid_space", "sess_bad value", ""},
		{"invalid_crlf", "sess_bad\r\nid", ""},
		{"invalid_unicode", "sess_中文", ""},
		{"exact_max_len", "sess_" + exact128, exact128},
		{"over_max_len", "sess_" + over128, ""},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := NormalizeSessionIDHeader(tc.in); got != tc.want {
				t.Fatalf("NormalizeSessionIDHeader(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestProvidersSendAttributionHeaders(t *testing.T) {
	t.Parallel()

	drivers := []struct {
		name      string
		driver    Driver
		sseOutput string
	}{
		{
			name:      "openai_responses",
			driver:    DriverOpenAIResponses,
			sseOutput: "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n",
		},
		{
			name:      "openai_chat",
			driver:    DriverOpenAIChat,
			sseOutput: "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n",
		},
		{
			name:      "anthropic",
			driver:    DriverAnthropic,
			sseOutput: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"usage\":{\"input_tokens\":1}}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		},
	}

	for _, dc := range drivers {
		dc := dc
		t.Run(dc.name, func(t *testing.T) {
			t.Parallel()

			var mu sync.Mutex
			var seen []http.Header

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seen = append(seen, r.Header.Clone())
				mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(dc.sseOutput))
			}))
			defer srv.Close()

			drain := func(p Provider, req *StreamRequest) {
				t.Helper()
				ch, err := p.Stream(context.Background(), req)
				if err != nil {
					t.Fatalf("Stream: %v", err)
				}
				for ev := range ch {
					if ev.Type == StreamEventError {
						t.Fatalf("stream error: %v", ev.Err)
					}
				}
			}

			prov, err := NewProviderWithOptions(ProviderOptions{
				Driver:     dc.driver,
				BaseURL:    srv.URL + "/v1",
				APIKey:     "sk-test",
				HTTPClient: srv.Client(),
			})
			if err != nil {
				t.Fatalf("NewProviderWithOptions: %v", err)
			}

			baseMsg := []Message{NewUserTextMessage("hi")}

			// 1. SessionID with sess_ prefix + auto-generated X-Request-Id
			drain(prov, &StreamRequest{
				Model:     "test-model",
				Messages:  baseMsg,
				SessionID: "sess_01d7c1e8-8a77-40b3-bbe5-05bf1473def7",
			})
			// 2. Second request (e.g. retry) -> same X-Session-Id, fresh X-Request-Id
			drain(prov, &StreamRequest{
				Model:     "test-model",
				Messages:  baseMsg,
				SessionID: "sess_01d7c1e8-8a77-40b3-bbe5-05bf1473def7",
			})
			// 3. Explicit RequestID + empty SessionID
			drain(prov, &StreamRequest{
				Model:     "test-model",
				Messages:  baseMsg,
				RequestID: "req_explicit_42",
			})

			// 4. Static ExtraHeaders override wins when explicitly configured
			provOverride, err := NewProviderWithOptions(ProviderOptions{
				Driver:     dc.driver,
				BaseURL:    srv.URL + "/v1",
				APIKey:     "sk-test",
				HTTPClient: srv.Client(),
				ExtraHeaders: map[string]string{
					"x-session-id": "static-session-override",
					"x-request-id": "static-req-override",
				},
			})
			if err != nil {
				t.Fatalf("NewProviderWithOptions override: %v", err)
			}
			drain(provOverride, &StreamRequest{
				Model:     "test-model",
				Messages:  baseMsg,
				SessionID: "sess_should_be_overridden",
			})

			mu.Lock()
			defer mu.Unlock()
			if len(seen) != 4 {
				t.Fatalf("expected 4 requests, got %d", len(seen))
			}

			if got := seen[0].Get(HeaderSessionID); got != "01d7c1e8-8a77-40b3-bbe5-05bf1473def7" {
				t.Fatalf("req[0] X-Session-Id = %q, want stripped UUID", got)
			}
			rid0 := seen[0].Get(HeaderRequestID)
			if _, err := uuid.Parse(rid0); err != nil {
				t.Fatalf("req[0] X-Request-Id = %q, want valid UUID: %v", rid0, err)
			}

			if got := seen[1].Get(HeaderSessionID); got != "01d7c1e8-8a77-40b3-bbe5-05bf1473def7" {
				t.Fatalf("req[1] X-Session-Id = %q, want same stripped UUID", got)
			}
			rid1 := seen[1].Get(HeaderRequestID)
			if _, err := uuid.Parse(rid1); err != nil {
				t.Fatalf("req[1] X-Request-Id = %q, want valid UUID: %v", rid1, err)
			}
			if rid1 == rid0 {
				t.Fatalf("expected distinct X-Request-Id across requests, both got %q", rid0)
			}

			if got := seen[2].Get(HeaderSessionID); got != "" {
				t.Fatalf("req[2] expected empty X-Session-Id, got %q", got)
			}
			if got := seen[2].Get(HeaderRequestID); got != "req_explicit_42" {
				t.Fatalf("req[2] X-Request-Id = %q, want req_explicit_42", got)
			}

			if got := seen[3].Get(HeaderSessionID); got != "static-session-override" {
				t.Fatalf("req[3] X-Session-Id = %q, want static-session-override", got)
			}
			if got := seen[3].Get(HeaderRequestID); got != "static-req-override" {
				t.Fatalf("req[3] X-Request-Id = %q, want static-req-override", got)
			}
		})
	}
}
