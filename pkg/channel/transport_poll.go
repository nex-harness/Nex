package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/store"
)

type pollRequestSpec struct {
	URL       string            `json:"url"`
	Method    string            `json:"method,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      string            `json:"body,omitempty"`
	TimeoutMS int               `json:"timeout_ms,omitempty"`
	DelayMS   int               `json:"delay_ms,omitempty"`
}

type pollParseResult struct {
	Events       []InboundEvent `json:"events,omitempty"`
	NextCursor   any            `json:"next_cursor,omitempty"`
	HasCursor    bool           `json:"-"`
	RetryAfterMS int            `json:"retry_after_ms,omitempty"`
	Error        string         `json:"error,omitempty"`
}

func (h *Hub) runPollLoop(ctx context.Context, inst store.ChannelInstanceRecord, m *appplugin.Manifest, secrets map[string]string) {
	h.setInstanceStatus(ctx, inst.ID, "polling", "", 0)

	// Load latest persisted transport state so restarts resume from the last committed cursor.
	transportState := map[string]any{}
	if fresh, err := h.store.GetChannelInstance(ctx, inst.ID); err == nil && fresh != nil && fresh.TransportState != nil {
		for k, v := range fresh.TransportState {
			transportState[k] = v
		}
	}

	// Allow plugin an optional one-time preparePoll() hook (e.g. Telegram deleteWebhook).
	_, _, _ = h.plugins.ExecChannelFnOptional(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "preparePoll", transportState)

	backoff := 2 * time.Second
	for ctx.Err() == nil {
		cursor := transportState["poll_cursor"]
		rawSpec, err := h.plugins.ExecChannelFn(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "buildPollRequest", cursor)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			h.setInstanceStatus(ctx, inst.ID, "error", "buildPollRequest: "+err.Error(), 0)
			if !sleepWithContext(ctx, backoff) {
				return
			}
			backoff = minDuration(backoff*2, 30*time.Second)
			continue
		}

		var spec pollRequestSpec
		if b, mErr := json.Marshal(rawSpec); mErr == nil {
			_ = json.Unmarshal(b, &spec)
		}
		if spec.DelayMS > 0 {
			if !sleepWithContext(ctx, time.Duration(spec.DelayMS)*time.Millisecond) {
				return
			}
		}
		if strings.TrimSpace(spec.URL) == "" {
			h.setInstanceStatus(ctx, inst.ID, "error", "buildPollRequest returned empty url", 0)
			if !sleepWithContext(ctx, 5*time.Second) {
				return
			}
			continue
		}
		if pErr := appplugin.CheckHTTPPermission(m, spec.URL); pErr != nil {
			h.setInstanceStatus(ctx, inst.ID, "error", pErr.Error(), 0)
			if !sleepWithContext(ctx, 10*time.Second) {
				return
			}
			continue
		}

		timeout := 45 * time.Second
		if spec.TimeoutMS > 0 {
			timeout = time.Duration(spec.TimeoutMS) * time.Millisecond
			if timeout > 95*time.Second {
				timeout = 95 * time.Second
			}
			if timeout < 2*time.Second {
				timeout = 2 * time.Second
			}
		}

		// Execute long-poll HTTP request directly in Go without holding any JS plugin lock!
		httpResp, reqErr := h.doPollHTTPRequest(ctx, spec, timeout)
		if reqErr != nil {
			if ctx.Err() != nil {
				return
			}
			h.setInstanceStatus(ctx, inst.ID, "error", "poll request failed: "+reqErr.Error(), 0)
			if !sleepWithContext(ctx, backoff) {
				return
			}
			backoff = minDuration(backoff*2, 30*time.Second)
			continue
		}

		parsedRaw, parseErr := h.plugins.ExecChannelFn(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "parsePollResponse", httpResp, cursor)
		if parseErr != nil {
			if ctx.Err() != nil {
				return
			}
			h.setInstanceStatus(ctx, inst.ID, "error", "parsePollResponse: "+parseErr.Error(), 0)
			if !sleepWithContext(ctx, backoff) {
				return
			}
			backoff = minDuration(backoff*2, 30*time.Second)
			continue
		}

		parsed := decodePollParseResult(parsedRaw)
		if parsed.Error != "" {
			h.setInstanceStatus(ctx, inst.ID, "error", parsed.Error, 0)
			wait := backoff
			if parsed.RetryAfterMS > 0 {
				wait = time.Duration(parsed.RetryAfterMS) * time.Millisecond
			}
			if !sleepWithContext(ctx, wait) {
				return
			}
			backoff = minDuration(backoff*2, 30*time.Second)
			continue
		}

		backoff = 2 * time.Second
		allOK := true
		var lastErr error
		for _, ev := range parsed.Events {
			if ctx.Err() != nil {
				return
			}
			if hErr := h.HandleInbound(ctx, inst, m, secrets, ev); hErr != nil {
				allOK = false
				lastErr = hErr
				break
			}
		}

		// Invariant (Zcode-aligned): only advance & persist poll cursor after every event
		// in the batch succeeds in business handling so transient failures stay retryable.
		if allOK {
			nowMs := time.Now().UnixMilli()
			if parsed.HasCursor {
				transportState["poll_cursor"] = parsed.NextCursor
				_ = h.store.UpdateChannelInstanceTransportState(ctx, inst.ID, transportState)
			}
			eventAt := int64(0)
			if len(parsed.Events) > 0 {
				eventAt = nowMs
			}
			h.setInstanceStatus(ctx, inst.ID, "polling", "", eventAt)
		} else {
			errMsg := "inbound handling failed"
			if lastErr != nil {
				errMsg = lastErr.Error()
			}
			h.setInstanceStatus(ctx, inst.ID, "error", errMsg, 0)
			if !sleepWithContext(ctx, 3*time.Second) {
				return
			}
		}
	}
}

func (h *Hub) doPollHTTPRequest(ctx context.Context, spec pollRequestSpec, timeout time.Duration) (*appplugin.HTTPResponse, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	method := strings.ToUpper(strings.TrimSpace(spec.Method))
	if method == "" {
		method = http.MethodGet
	}
	var bodyReader io.Reader
	if spec.Body != "" {
		bodyReader = strings.NewReader(spec.Body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, spec.URL, bodyReader)
	if err != nil {
		return nil, err
	}
	for k, v := range spec.Headers {
		req.Header.Set(k, v)
	}

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	hdrs := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			hdrs[strings.ToLower(k)] = vals[0]
		}
	}
	return &appplugin.HTTPResponse{
		Status:  resp.StatusCode,
		OK:      resp.StatusCode >= 200 && resp.StatusCode < 300,
		Headers: hdrs,
		Body:    string(raw),
	}, nil
}

func decodePollParseResult(raw any) pollParseResult {
	var out pollParseResult
	b, err := json.Marshal(raw)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) == nil {
		if v, ok := m["next_cursor"]; ok && string(v) != "null" {
			out.HasCursor = true
		}
	}
	return out
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func fmtErr(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%v", err)
}
