package ai

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
)

const (
	// HeaderSessionID identifies the conversation session on outbound LLM HTTP requests.
	// Canonicalized by net/http to "X-Session-Id" on HTTP/1.1 and "x-session-id" on HTTP/2.
	HeaderSessionID = "X-Session-Id"

	// HeaderRequestID uniquely identifies each physical outbound LLM HTTP request (including retries).
	// Canonicalized by net/http to "X-Request-Id" on HTTP/1.1 and "x-request-id" on HTTP/2.
	HeaderRequestID = "X-Request-Id"

	sessionIDInternalPrefix = "sess_"
	maxAttributionHeaderLen = 128
)

// NormalizeSessionIDHeader strips the internal "sess_" prefix (when followed by a non-empty suffix)
// and validates that the resulting value is safe for outbound HTTP headers.
// Invalid or oversized values return "" so header validation never blocks a model request.
func NormalizeSessionIDHeader(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, sessionIDInternalPrefix) && len(v) > len(sessionIDInternalPrefix) {
		v = v[len(sessionIDInternalPrefix):]
	}
	if !isSafeAttributionHeaderValue(v) {
		return ""
	}
	return v
}

// NormalizeRequestIDHeader trims and validates a caller-supplied request ID for HTTP header use.
// Invalid or oversized values return "".
func NormalizeRequestIDHeader(raw string) string {
	v := strings.TrimSpace(raw)
	if !isSafeAttributionHeaderValue(v) {
		return ""
	}
	return v
}

// NewRequestID generates a fresh UUID suitable for X-Request-Id.
func NewRequestID() string {
	return uuid.NewString()
}

func isSafeAttributionHeaderValue(v string) bool {
	if len(v) == 0 || len(v) > maxAttributionHeaderLen {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == ':' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func applyAttributionHeaders(h http.Header, req *StreamRequest) {
	if h == nil {
		return
	}
	var rawSessionID, rawRequestID string
	if req != nil {
		rawSessionID = req.SessionID
		rawRequestID = req.RequestID
	}
	if sid := NormalizeSessionIDHeader(rawSessionID); sid != "" {
		h.Set(HeaderSessionID, sid)
	}
	rid := NormalizeRequestIDHeader(rawRequestID)
	if rid == "" {
		rid = NewRequestID()
	}
	h.Set(HeaderRequestID, rid)
}
