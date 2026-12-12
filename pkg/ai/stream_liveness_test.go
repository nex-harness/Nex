package ai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func sseServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func drainStream(t *testing.T, prov Provider) []StreamEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ch, err := prov.Stream(ctx, &StreamRequest{Model: "m", Messages: []Message{NewUserTextMessage("hi")}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var evs []StreamEvent
	for ev := range ch {
		evs = append(evs, ev)
	}
	return evs
}

func hasEvent(evs []StreamEvent, typ StreamEventType) bool {
	for _, ev := range evs {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

func lastErr(evs []StreamEvent) error {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == StreamEventError {
			return evs[i].Err
		}
	}
	return nil
}

func TestSSEScannerSurfacesStandaloneComments(t *testing.T) {
	s := NewSSEScanner(strings.NewReader(": keepalive\n\ndata: {\"a\":1}\n\n"))
	f, err := s.Next(context.Background())
	if err != nil || !f.Comment {
		t.Fatalf("expected comment frame, got %+v err=%v", f, err)
	}
	f, err = s.Next(context.Background())
	if err != nil || f.Comment || f.Data != `{"a":1}` {
		t.Fatalf("expected data frame, got %+v err=%v", f, err)
	}
}

func TestDriversEmitPingForKeepaliveFrames(t *testing.T) {
	cases := []struct {
		name   string
		driver Driver
		body   string
	}{
		{"anthropic", DriverAnthropic, "event: ping\ndata: {\"type\":\"ping\"}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"},
		{"responses", DriverOpenAIResponses, "data: {\"type\":\"response.in_progress\"}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":{}}\n\n"},
		{"chat", DriverOpenAIChat, ": OPENROUTER PROCESSING\n\n" +
			"data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := sseServer(t, tc.body)
			prov, err := NewProvider(tc.driver, srv.URL+"/v1", "k", srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			evs := drainStream(t, prov)
			if !hasEvent(evs, StreamEventPing) {
				t.Fatalf("expected a ping event, got %+v", evs)
			}
			if !hasEvent(evs, StreamEventDone) || lastErr(evs) != nil {
				t.Fatalf("expected clean completion, got %+v", evs)
			}
		})
	}
}

func TestDriversReportEmptyTruncatedStreamAsError(t *testing.T) {
	cases := []struct {
		name   string
		driver Driver
		body   string
	}{
		{"anthropic", DriverAnthropic, "event: ping\ndata: {\"type\":\"ping\"}\n\n"},
		{"responses", DriverOpenAIResponses, "data: {\"type\":\"response.created\"}\n\n"},
		{"chat", DriverOpenAIChat, ": keepalive\n\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := sseServer(t, tc.body)
			prov, err := NewProvider(tc.driver, srv.URL+"/v1", "k", srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			evs := drainStream(t, prov)
			if hasEvent(evs, StreamEventDone) {
				t.Fatalf("truncated empty stream must not complete, got %+v", evs)
			}
			if err := lastErr(evs); !errors.Is(err, ErrStreamEndedEmpty) {
				t.Fatalf("expected ErrStreamEndedEmpty, got %v", err)
			}
		})
	}
}

func TestDriversReportThinkingOnlyTruncatedStreamAsError(t *testing.T) {
	cases := []struct {
		name   string
		driver Driver
		body   string
	}{
		{
			"anthropic",
			DriverAnthropic,
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"still thinking...\"}}\n\n" +
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
		},
		{
			"responses",
			DriverOpenAIResponses,
			"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"rs_1\",\"type\":\"reasoning\"}}\n\n" +
				"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"rs_1\",\"type\":\"reasoning\",\"encrypted_content\":\"enc_123\"}}\n\n",
		},
		{
			"chat",
			DriverOpenAIChat,
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"hmm\"}}]}\n\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := sseServer(t, tc.body)
			prov, err := NewProvider(tc.driver, srv.URL+"/v1", "k", srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			evs := drainStream(t, prov)
			if hasEvent(evs, StreamEventDone) {
				t.Fatalf("thinking-only truncated stream must not emit StreamEventDone, got %+v", evs)
			}
			if err := lastErr(evs); !errors.Is(err, ErrStreamEndedEmpty) {
				t.Fatalf("expected ErrStreamEndedEmpty, got %v", err)
			}
		})
	}
}
