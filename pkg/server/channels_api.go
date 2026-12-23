package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/channel"
	"github.com/nex-harness/nex/pkg/store"
)

func (s *Server) handleChannelDrivers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.channelHub == nil {
		writeJSON(w, http.StatusOK, []channel.DriverInfo{})
		return
	}
	drivers, err := s.channelHub.ListDrivers(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, drivers)
}

func (s *Server) handleChannels(w http.ResponseWriter, r *http.Request) {
	if s.channelHub == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("channel hub not initialized"))
		return
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		list, err := s.channelHub.ListInstanceViews(ctx)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, list)

	case http.MethodPost:
		var body struct {
			ID       string                      `json:"id"`
			PluginID string                      `json:"plugin_id"`
			Name     string                      `json:"name"`
			Enabled  *bool                       `json:"enabled"`
			Config   map[string]any              `json:"config"`
			Secrets  map[string]string           `json:"secrets"`
			Policy   *store.ChannelInstancePolicy `json:"policy"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		pluginID := strings.TrimSpace(body.PluginID)
		if pluginID == "" {
			writeErr(w, http.StatusBadRequest, errors.New("plugin_id is required"))
			return
		}
		rec, m, err := s.appPluginHost.LoadPluginAndManifest(ctx, pluginID)
		if err != nil || rec == nil || m == nil || !m.ProvidesCapability("im.channel") {
			writeErr(w, http.StatusBadRequest, errors.New("plugin_id is not an installed im.channel driver"))
			return
		}
		id := strings.TrimSpace(body.ID)
		if id == "" {
			id = "ch_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		}
		name := strings.TrimSpace(body.Name)
		if name == "" {
			name = m.Name
		}
		enabled := true
		if body.Enabled != nil {
			enabled = *body.Enabled
		}
		policy := store.DefaultChannelInstancePolicy()
		if body.Policy != nil {
			policy = store.NormalizeChannelInstancePolicy(*body.Policy)
		}
		inst := store.ChannelInstanceRecord{
			ID:       id,
			PluginID: pluginID,
			Name:     name,
			Enabled:  enabled,
			Config:   body.Config,
			Policy:   policy,
		}
		if err := s.store.UpsertChannelInstance(ctx, inst, body.Secrets); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		_ = s.channelHub.ReconcileInstance(ctx, id)
		view, err := s.channelHub.GetInstanceView(ctx, id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusCreated, view)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleChannelSubroutes(w http.ResponseWriter, r *http.Request) {
	if s.channelHub == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("channel hub not initialized"))
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/channels/")
	rest = strings.TrimLeft(rest, "/")
	if rest == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	parts := strings.SplitN(rest, "/", 3)
	instanceID := parts[0]
	sub := ""
	subArg := ""
	if len(parts) >= 2 {
		sub = parts[1]
	}
	if len(parts) == 3 {
		subArg = parts[2]
	}

	ctx := r.Context()

	if sub == "" {
		switch r.Method {
		case http.MethodGet:
			view, err := s.channelHub.GetInstanceView(ctx, instanceID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			if view == nil {
				writeErr(w, http.StatusNotFound, errors.New("channel instance not found"))
				return
			}
			writeJSON(w, http.StatusOK, view)

		case http.MethodPut:
			existing, err := s.store.GetChannelInstance(ctx, instanceID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			if existing == nil {
				writeErr(w, http.StatusNotFound, errors.New("channel instance not found"))
				return
			}
			var body struct {
				Name    *string                      `json:"name"`
				Enabled *bool                        `json:"enabled"`
				Config  map[string]any               `json:"config"`
				Secrets map[string]string            `json:"secrets"`
				Policy  *store.ChannelInstancePolicy `json:"policy"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			if body.Name != nil && strings.TrimSpace(*body.Name) != "" {
				existing.Name = strings.TrimSpace(*body.Name)
			}
			if body.Enabled != nil {
				existing.Enabled = *body.Enabled
			}
			if body.Config != nil {
				existing.Config = body.Config
			}
			if body.Policy != nil {
				existing.Policy = store.NormalizeChannelInstancePolicy(*body.Policy)
			}
			if err := s.store.UpsertChannelInstance(ctx, *existing, body.Secrets); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			_ = s.channelHub.ReconcileInstance(ctx, instanceID)
			view, _ := s.channelHub.GetInstanceView(ctx, instanceID)
			writeJSON(w, http.StatusOK, view)

		case http.MethodDelete:
			if err := s.store.DeleteChannelInstance(ctx, instanceID); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			_ = s.channelHub.ReconcileInstance(ctx, instanceID)
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	switch sub {
	case "test":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		res, err := s.channelHub.TestInstance(ctx, instanceID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, res)

	case "bind-code":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		res, err := s.channelHub.CreateBindCode(ctx, instanceID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, res)

	case "bindings":
		if subArg == "" {
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			list, err := s.store.ListChannelBindings(ctx, instanceID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			writeJSON(w, http.StatusOK, list)
			return
		}
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if err := s.store.DeleteChannelBinding(ctx, subArg); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// handleChannelWebhook is an external platform webhook ingress exempted from Web UI cookie auth.
// Each im.channel plugin MUST verify platform signatures or shared secrets inside onWebhook().
func (s *Server) handleChannelWebhook(w http.ResponseWriter, r *http.Request) {
	if s.channelHub == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	instanceID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/channels/webhook/"), "/")
	if idx := strings.IndexByte(instanceID, '/'); idx > 0 {
		instanceID = instanceID[:idx]
	}
	if instanceID == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	hdrs := make(map[string]string, len(r.Header))
	for k, vals := range r.Header {
		if len(vals) > 0 {
			hdrs[strings.ToLower(k)] = vals[0]
		}
	}
	query := make(map[string]string, len(r.URL.Query()))
	for k, vals := range r.URL.Query() {
		if len(vals) > 0 {
			query[k] = vals[0]
		}
	}

	resp, err := s.channelHub.HandleWebhook(r.Context(), instanceID, channel.WebhookRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Query:   query,
		Headers: hdrs,
		Body:    string(rawBody),
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	for k, v := range resp.Headers {
		w.Header().Set(k, v)
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	status := resp.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if resp.Body != "" {
		_, _ = w.Write([]byte(resp.Body))
	}
}
