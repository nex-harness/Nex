package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// HandleWebhook routes an external platform webhook HTTP request to the target bot instance's
// plugin onWebhook() handler, executes verified inbound events, and returns the plugin's HTTP response.
func (h *Hub) HandleWebhook(ctx context.Context, instanceID string, req WebhookRequest) (*WebhookResponse, error) {
	inst, err := h.store.GetChannelInstance(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	if inst == nil {
		return &WebhookResponse{Status: http.StatusNotFound, Body: `{"error":"channel instance not found"}`}, nil
	}
	if !inst.Enabled {
		return &WebhookResponse{Status: http.StatusServiceUnavailable, Body: `{"error":"channel instance disabled"}`}, nil
	}

	rec, m, err := h.plugins.LoadPluginAndManifest(ctx, inst.PluginID)
	if err != nil || rec == nil || !rec.Enabled || m == nil {
		return &WebhookResponse{Status: http.StatusServiceUnavailable, Body: `{"error":"channel driver unavailable"}`}, nil
	}
	if m.Channel == nil || !m.Channel.SupportsTransport("webhook") {
		return &WebhookResponse{Status: http.StatusBadRequest, Body: `{"error":"channel driver does not support webhook transport"}`}, nil
	}
	secrets, err := h.store.DecryptChannelInstanceSecrets(ctx, inst.ID)
	if err != nil {
		return nil, err
	}

	raw, err := h.plugins.ExecChannelFn(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "onWebhook", req)
	if err != nil {
		h.setInstanceStatus(ctx, inst.ID, "error", "onWebhook: "+err.Error(), 0)
		return nil, fmt.Errorf("channel webhook error: %w", err)
	}
	if raw == nil {
		return nil, errors.New("channel plugin onWebhook returned empty response")
	}

	var resp WebhookResponse
	if b, mErr := json.Marshal(raw); mErr == nil {
		_ = json.Unmarshal(b, &resp)
	}
	if resp.Status == 0 {
		resp.Status = http.StatusOK
	}

	// Only dispatch events if the plugin accepted the request (2xx).
	if resp.Status >= 200 && resp.Status < 300 && len(resp.Events) > 0 {
		for _, ev := range resp.Events {
			if hErr := h.HandleInbound(ctx, *inst, m, secrets, ev); hErr != nil {
				h.setInstanceStatus(ctx, inst.ID, "error", hErr.Error(), 0)
			}
		}
		h.setInstanceStatus(ctx, inst.ID, "webhook", "", time.Now().UnixMilli())
	}
	return &resp, nil
}
