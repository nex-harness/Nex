package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/protocol"
)

const serverACPKey = "server.acp.agents"

// acpToolGroups lists every Nex tool group that may be exposed to an external ACP Agent.
// Tool authorization is configured per Runner and never enabled implicitly.
var acpToolGroups = map[string]bool{
	"sessions":  true,
	"runners":   true,
	"delegate":  true,
	"schedule":  true,
	"memory":    true,
	"codemode":  true,
	"browser":   true,
	"computer":  true,
	"image":     true,
	"artifact":  true,
	"team":      true,
	"todo":      true,
	"questions": true,
}

// acpConfigs returns the persisted ACP Agent configs. An empty runnerID returns every
// Runner's configs; otherwise only the entries targeting that Runner are returned.
func (s *Server) acpConfigs(ctx context.Context, runnerID string) []acp.Config {
	raw, err := s.store.GetKVSetting(ctx, serverACPKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var all []acp.Config
	if json.Unmarshal([]byte(raw), &all) != nil {
		return nil
	}
	runnerID = strings.TrimSpace(runnerID)
	out := make([]acp.Config, 0, len(all))
	for _, c := range all {
		if !acp.ValidAgent(c.AgentID) || strings.TrimSpace(c.RunnerID) == "" {
			continue
		}
		if runnerID != "" && c.RunnerID != runnerID {
			continue
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Server) loadACPConfigs(ctx context.Context) ([]acp.Config, error) {
	raw, err := s.store.GetKVSetting(ctx, serverACPKey)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var all []acp.Config
	if err := json.Unmarshal([]byte(raw), &all); err != nil {
		return nil, err
	}
	return all, nil
}

func (s *Server) saveACPConfigs(ctx context.Context, configs []acp.Config) error {
	b, err := json.Marshal(configs)
	if err != nil {
		return err
	}
	return s.store.SetKVSetting(ctx, serverACPKey, string(b))
}

// acpConfigPos returns the index of the entry matching runner_id + agent_id, or -1.
func acpConfigPos(configs []acp.Config, runnerID, agentID string) int {
	for i := range configs {
		if configs[i].RunnerID == runnerID && configs[i].AgentID == agentID {
			return i
		}
	}
	return -1
}

// normalizeACPTools validates and de-duplicates the authorized tool groups.
func normalizeACPTools(in []string) ([]string, error) {
	if len(in) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		g := strings.TrimSpace(raw)
		if g == "" {
			continue
		}
		if !acpToolGroups[g] {
			return nil, fmt.Errorf("unknown ACP tool group %q", g)
		}
		if seen[g] {
			continue
		}
		seen[g] = true
		out = append(out, g)
	}
	sort.Strings(out)
	return out, nil
}

func (s *Server) acpRunnerExists(ctx context.Context, runnerID string) bool {
	rec, err := s.store.GetRunner(ctx, runnerID)
	return err == nil && rec != nil
}

func (s *Server) handleACPAgents(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		configs, err := s.loadACPConfigs(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		out := make([]acp.Config, 0, len(configs))
		for _, c := range configs {
			if !acp.ValidAgent(c.AgentID) || strings.TrimSpace(c.RunnerID) == "" {
				continue
			}
			out = append(out, c)
		}
		writeJSON(w, http.StatusOK, out)

	case http.MethodPut:
		var req struct {
			RunnerID string   `json:"runner_id"`
			AgentID  string   `json:"agent_id"`
			Enabled  bool     `json:"enabled"`
			Tools    []string `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		runnerID := strings.TrimSpace(req.RunnerID)
		agentID := strings.TrimSpace(req.AgentID)
		if runnerID == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("runner_id is required"))
			return
		}
		if !acp.ValidAgent(agentID) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("unknown ACP agent %q", agentID))
			return
		}
		tools, err := normalizeACPTools(req.Tools)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if !s.acpRunnerExists(r.Context(), runnerID) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("runner %q not found", runnerID))
			return
		}

		var saved acp.Config
		err = s.mutateACPConfigs(r.Context(), func(all []acp.Config) ([]acp.Config, error) {
			next := append([]acp.Config(nil), all...)
			if i := acpConfigPos(next, runnerID, agentID); i >= 0 {
				// Preserve the last probe result; probe output is only ever written by handleACPProbe.
				saved = next[i]
			}
			saved.RunnerID = runnerID
			saved.AgentID = agentID
			saved.Enabled = req.Enabled
			saved.Tools = tools
			if i := acpConfigPos(next, runnerID, agentID); i >= 0 {
				next[i] = saved
			} else {
				next = append(next, saved)
			}
			return next, nil
		})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, saved)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleACPProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RunnerID string `json:"runner_id"`
		AgentID  string `json:"agent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	runnerID := strings.TrimSpace(req.RunnerID)
	agentID := strings.TrimSpace(req.AgentID)
	if runnerID == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("runner_id is required"))
		return
	}
	if !acp.ValidAgent(agentID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unknown ACP agent %q", agentID))
		return
	}
	if !s.acpRunnerExists(r.Context(), runnerID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("runner %q not found", runnerID))
		return
	}

	env, err := protocol.NewEnvelope(protocol.TypeACPProbe, map[string]string{"agent_id": agentID})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	resp, err := s.callRunnerRPC(r.Context(), runnerID, env, 65*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	// The probe payload always comes from the Runner; the client never supplies it.
	var result acp.ProbeResult
	if len(resp.Payload) == 0 || json.Unmarshal(resp.Payload, &result) != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("invalid acp.probe response from runner %q", runnerID))
		return
	}
	if result.Error != "" {
		// Surface the Runner-side failure without persisting a bogus capability set.
		writeJSON(w, http.StatusOK, result)
		return
	}

	if err := s.mutateACPConfigs(r.Context(), func(all []acp.Config) ([]acp.Config, error) {
		next := append([]acp.Config(nil), all...)
		i := acpConfigPos(next, runnerID, agentID)
		if i < 0 {
			// Persist non-sensitive probe results without implicitly enabling the Agent.
			next = append(next, acp.Config{
				RunnerID: runnerID,
				AgentID:  agentID,
				Enabled:  false,
				Tools:    []string{},
				Probe:    &result,
			})
			return next, nil
		}
		next[i].Probe = &result
		return next, nil
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// mutateACPConfigs serializes the read-modify-write cycle over the persisted ACP configs
// and pushes a config sync so every online Runner observes the new authorization set.
func (s *Server) mutateACPConfigs(ctx context.Context, fn func([]acp.Config) ([]acp.Config, error)) error {
	s.acpMu.Lock()
	defer s.acpMu.Unlock()

	all, err := s.loadACPConfigs(ctx)
	if err != nil {
		return err
	}
	next, err := fn(all)
	if err != nil {
		return err
	}
	if err := s.saveACPConfigs(ctx, next); err != nil {
		return err
	}
	_, _ = s.store.BumpConfigRev(ctx)
	s.BroadcastConfigSync(ctx)
	return nil
}
