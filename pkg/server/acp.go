package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/protocol"
)

const (
	serverACPKey      = "server.acp.agents"
	serverACPToolsKey = "server.acp.tools"
)

// acpToolGroups lists every Nex tool group that may be exposed to an external ACP Agent.
// Tool authorization is global across all ACP agents and defaults to off.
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
	"env":       true,
	"skills":    true,
}

func (s *Server) loadGlobalACPTools(ctx context.Context) ([]string, bool) {
	raw, err := s.store.GetKVSetting(ctx, serverACPToolsKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var list []string
	if json.Unmarshal([]byte(raw), &list) != nil {
		return nil, false
	}
	norm, err := normalizeACPTools(list)
	if err != nil {
		return []string{}, true
	}
	return norm, true
}

func (s *Server) saveGlobalACPTools(ctx context.Context, tools []string) error {
	b, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	return s.store.SetKVSetting(ctx, serverACPToolsKey, string(b))
}

// acpConfigs returns the persisted ACP Agent configs. An empty runnerID returns every
// Runner's configs; otherwise only the entries targeting that Runner are returned.
// When global ACP tool authorization has been saved, it overrides every entry's Tools.
func (s *Server) acpConfigs(ctx context.Context, runnerID string) []acp.Config {
	raw, err := s.store.GetKVSetting(ctx, serverACPKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var all []acp.Config
	if json.Unmarshal([]byte(raw), &all) != nil {
		return nil
	}
	globalTools, hasGlobalTools := s.loadGlobalACPTools(ctx)
	runnerID = strings.TrimSpace(runnerID)
	out := make([]acp.Config, 0, len(all))
	for _, c := range all {
		if !acp.ValidAgent(c.AgentID) || strings.TrimSpace(c.RunnerID) == "" {
			continue
		}
		if runnerID != "" && c.RunnerID != runnerID {
			continue
		}
		if hasGlobalTools {
			c.Tools = append([]string(nil), globalTools...)
		} else if c.Tools == nil {
			c.Tools = []string{}
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// acpAvailability maps runner_id -> enabled ACP agent ids so every Runner knows which
// ACP agents can be delegated to, and on which Runner (ACP agents are installed and
// logged in per machine).
func (s *Server) acpAvailability(ctx context.Context) map[string][]string {
	all, err := s.loadACPConfigs(ctx)
	if err != nil {
		return nil
	}
	out := make(map[string][]string)
	for _, c := range all {
		runnerID := strings.TrimSpace(c.RunnerID)
		if !c.Enabled || runnerID == "" || !acp.ValidAgent(c.AgentID) {
			continue
		}
		if !slices.Contains(out[runnerID], c.AgentID) {
			out[runnerID] = append(out[runnerID], c.AgentID)
		}
	}
	for runnerID := range out {
		slices.Sort(out[runnerID])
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

func (s *Server) runnerSupportsACP(runnerID string) error {
	meta := s.getRunnerRuntimeMetaCopy(runnerID)
	if meta == nil || !meta.Online {
		return fmt.Errorf("runner %q is offline", runnerID)
	}
	if !hasRunnerCapability(meta.Capabilities, protocol.CapabilityACPV1) {
		ver := strings.TrimSpace(meta.Version)
		if ver == "" {
			ver = "unknown"
		}
		return fmt.Errorf("runner %q (version %s) does not support ACP; please upgrade nex-runner first", runnerID, ver)
	}
	return nil
}

func (s *Server) handleACPTools(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		tools, hasGlobal := s.loadGlobalACPTools(r.Context())
		if !hasGlobal {
			// Migration fallback: union any legacy per-agent tool lists if present.
			configs, _ := s.loadACPConfigs(r.Context())
			seen := map[string]bool{}
			for _, c := range configs {
				for _, g := range c.Tools {
					if acpToolGroups[g] && !seen[g] {
						seen[g] = true
						tools = append(tools, g)
					}
				}
			}
			sort.Strings(tools)
			if tools == nil {
				tools = []string{}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"tools": tools})

	case http.MethodPut:
		var req struct {
			Tools []string `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		tools, err := normalizeACPTools(req.Tools)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		s.acpMu.Lock()
		if err := s.saveGlobalACPTools(r.Context(), tools); err != nil {
			s.acpMu.Unlock()
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		// Keep persisted per-agent Tools aligned for backwards-compatible consumers.
		if all, lErr := s.loadACPConfigs(r.Context()); lErr == nil && len(all) > 0 {
			for i := range all {
				all[i].Tools = append([]string(nil), tools...)
			}
			_ = s.saveACPConfigs(r.Context(), all)
		}
		_, _ = s.store.BumpConfigRev(r.Context())
		s.acpMu.Unlock()
		s.BroadcastConfigSync(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"tools": tools})

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleACPAgents(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		configs, err := s.loadACPConfigs(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		globalTools, hasGlobal := s.loadGlobalACPTools(r.Context())
		out := make([]acp.Config, 0, len(configs))
		for _, c := range configs {
			if !acp.ValidAgent(c.AgentID) || strings.TrimSpace(c.RunnerID) == "" {
				continue
			}
			if hasGlobal {
				c.Tools = append([]string(nil), globalTools...)
			} else if c.Tools == nil {
				c.Tools = []string{}
			}
			out = append(out, c)
		}
		writeJSON(w, http.StatusOK, out)

	case http.MethodPut:
		var req struct {
			RunnerID string   `json:"runner_id"`
			AgentID  string   `json:"agent_id"`
			Name         string   `json:"name"`
			Command      string   `json:"command"`
			UsageCommand string   `json:"usage_command"`
			Enabled      bool     `json:"enabled"`
			Tools        []string `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		runnerID := strings.TrimSpace(req.RunnerID)
		agentID := strings.TrimSpace(req.AgentID)
		name := strings.TrimSpace(req.Name)
		command := strings.TrimSpace(req.Command)
		usageCommand := strings.TrimSpace(req.UsageCommand)
		if runnerID == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("runner_id is required"))
			return
		}
		if !acp.ValidAgent(agentID) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid ACP agent id %q", agentID))
			return
		}
		if command != "" {
			if argv, err := acp.SplitCommand(command); err != nil || len(argv) == 0 {
				if err == nil {
					err = fmt.Errorf("command cannot be empty")
				}
				writeErr(w, http.StatusBadRequest, err)
				return
			}
		} else if !acp.IsBuiltinAgent(agentID) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("command is required for custom ACP agent %q", agentID))
			return
		}
		if usageCommand != "" {
			if argv, err := acp.SplitCommand(usageCommand); err != nil || len(argv) == 0 {
				if err == nil {
					err = fmt.Errorf("usage_command cannot be empty")
				}
				writeErr(w, http.StatusBadRequest, err)
				return
			}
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

		globalTools, hasGlobal := s.loadGlobalACPTools(r.Context())
		if hasGlobal && req.Tools == nil {
			tools = append([]string(nil), globalTools...)
		}

		var saved acp.Config
		err = s.mutateACPConfigs(r.Context(), func(all []acp.Config) ([]acp.Config, error) {
			next := append([]acp.Config(nil), all...)
			if i := acpConfigPos(next, runnerID, agentID); i >= 0 {
				// Preserve the last probe/usage results unless the relevant command changed.
				saved = next[i]
				if saved.Command != command {
					saved.Probe = nil
				}
				if saved.Command != command || saved.UsageCommand != usageCommand {
					saved.Usage = nil
				}
			}
			saved.RunnerID = runnerID
			saved.AgentID = agentID
			saved.Name = name
			saved.Command = command
			saved.UsageCommand = usageCommand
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

	case http.MethodDelete:
		runnerID := strings.TrimSpace(r.URL.Query().Get("runner_id"))
		agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
		if runnerID == "" || agentID == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("runner_id and agent_id are required"))
			return
		}
		if !acp.ValidAgent(agentID) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid ACP agent id %q", agentID))
			return
		}
		if err := s.mutateACPConfigs(r.Context(), func(all []acp.Config) ([]acp.Config, error) {
			next := make([]acp.Config, 0, len(all))
			for _, c := range all {
				if c.RunnerID == runnerID && c.AgentID == agentID {
					continue
				}
				next = append(next, c)
			}
			return next, nil
		}); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})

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
		Command  string `json:"command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	runnerID := strings.TrimSpace(req.RunnerID)
	agentID := strings.TrimSpace(req.AgentID)
	customCmd := strings.TrimSpace(req.Command)
	if runnerID == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("runner_id is required"))
		return
	}
	if !acp.ValidAgent(agentID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid ACP agent id %q", agentID))
		return
	}
	if !s.acpRunnerExists(r.Context(), runnerID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("runner %q not found", runnerID))
		return
	}
	if meta := s.getRunnerRuntimeMetaCopy(runnerID); meta == nil || !meta.Online {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("runner %q is offline", runnerID))
		return
	}
	if err := s.runnerSupportsACP(runnerID); err != nil {
		writeJSON(w, http.StatusOK, acp.ProbeResult{Error: err.Error()})
		return
	}
	if customCmd == "" {
		if all, err := s.loadACPConfigs(r.Context()); err == nil {
			if i := acpConfigPos(all, runnerID, agentID); i >= 0 {
				customCmd = all[i].Command
			}
		}
	}

	env, err := protocol.NewEnvelope(protocol.TypeACPProbe, map[string]string{
		"agent_id": agentID,
		"command":  customCmd,
	})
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
		// Persist non-sensitive probe failure metadata (like version/auth_methods/authenticated=false)
		// if we got past initialize, or just return the failure without enabling.
		if result.ProtocolVersion > 0 {
			_ = s.mutateACPConfigs(r.Context(), func(all []acp.Config) ([]acp.Config, error) {
				next := append([]acp.Config(nil), all...)
				if i := acpConfigPos(next, runnerID, agentID); i >= 0 {
					next[i].Probe = &result
					return next, nil
				}
				return all, nil
			})
		}
		writeJSON(w, http.StatusOK, result)
		return
	}

	// Persist the probe result onto the configured entry only; probing must never
	// implicitly add an agent to a Runner's configured list.
	if err := s.mutateACPConfigs(r.Context(), func(all []acp.Config) ([]acp.Config, error) {
		next := append([]acp.Config(nil), all...)
		if i := acpConfigPos(next, runnerID, agentID); i >= 0 {
			next[i].Probe = &result
		}
		return next, nil
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleACPLogin(w http.ResponseWriter, r *http.Request) {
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
	if runnerID == "" || !acp.ValidAgent(agentID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("valid runner_id and agent_id are required"))
		return
	}
	if !s.acpRunnerExists(r.Context(), runnerID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("runner %q not found", runnerID))
		return
	}
	if meta := s.getRunnerRuntimeMetaCopy(runnerID); meta == nil || !meta.Online {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("runner %q is offline", runnerID))
		return
	}
	if err := s.runnerSupportsACP(runnerID); err != nil {
		writeJSON(w, http.StatusOK, acp.LoginResult{Error: err.Error()})
		return
	}
	env, err := protocol.NewEnvelope(protocol.TypeACPLogin, map[string]string{"agent_id": agentID})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	resp, err := s.callRunnerRPC(r.Context(), runnerID, env, 20*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var result acp.LoginResult
	if len(resp.Payload) == 0 || json.Unmarshal(resp.Payload, &result) != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("invalid acp.login response from runner %q", runnerID))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleACPInstall(w http.ResponseWriter, r *http.Request) {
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
	if runnerID == "" || !acp.IsBuiltinAgent(agentID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("valid runner_id and built-in agent_id are required"))
		return
	}
	if !s.acpRunnerExists(r.Context(), runnerID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("runner %q not found", runnerID))
		return
	}
	if meta := s.getRunnerRuntimeMetaCopy(runnerID); meta == nil || !meta.Online {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("runner %q is offline", runnerID))
		return
	}
	if err := s.runnerSupportsACP(runnerID); err != nil {
		writeJSON(w, http.StatusOK, acp.InstallResult{Error: err.Error()})
		return
	}
	env, err := protocol.NewEnvelope(protocol.TypeACPInstall, map[string]string{"agent_id": agentID})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	resp, err := s.callRunnerRPC(r.Context(), runnerID, env, 5*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var result acp.InstallResult
	if len(resp.Payload) == 0 || json.Unmarshal(resp.Payload, &result) != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("invalid acp.install response from runner %q", runnerID))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// handleACPUsage exposes the agent's account quota/usage via HTTP and Runner RPC.
// GET/POST /api/v1/acp/usage?runner_id=...&agent_id=... (POST also accepts a JSON body
// with an optional "command" override) returns a normalized acp.UsageResult and caches
// it on the matching ACP config entry for later consumers (UI, automations, CLI).
func (s *Server) handleACPUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RunnerID string `json:"runner_id"`
		AgentID  string `json:"agent_id"`
		Command  string `json:"command"`
	}
	if r.Method == http.MethodPost && r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil && err != io.EOF {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	runnerID := strings.TrimSpace(req.RunnerID)
	if runnerID == "" {
		runnerID = strings.TrimSpace(r.URL.Query().Get("runner_id"))
	}
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		agentID = strings.TrimSpace(r.URL.Query().Get("agent_id"))
	}
	command := strings.TrimSpace(req.Command)
	if command == "" {
		command = strings.TrimSpace(r.URL.Query().Get("command"))
	}
	if runnerID == "" || !acp.ValidAgent(agentID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("valid runner_id and agent_id are required"))
		return
	}
	if !s.acpRunnerExists(r.Context(), runnerID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("runner %q not found", runnerID))
		return
	}
	if meta := s.getRunnerRuntimeMetaCopy(runnerID); meta == nil || !meta.Online {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("runner %q is offline", runnerID))
		return
	}
	if err := s.runnerSupportsACP(runnerID); err != nil {
		writeJSON(w, http.StatusOK, acp.UsageResult{
			AgentID:   agentID,
			FetchedAt: time.Now().UTC().Format(time.RFC3339),
			Error:     err.Error(),
		})
		return
	}
	if command != "" {
		if argv, err := acp.SplitCommand(command); err != nil || len(argv) == 0 {
			if err == nil {
				err = fmt.Errorf("command cannot be empty")
			}
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	agentCommand := ""
	if all, err := s.loadACPConfigs(r.Context()); err == nil {
		if i := acpConfigPos(all, runnerID, agentID); i >= 0 {
			if command == "" {
				command = strings.TrimSpace(all[i].UsageCommand)
			}
			agentCommand = strings.TrimSpace(all[i].Command)
		}
	}

	env, err := protocol.NewEnvelope(protocol.TypeACPUsage, map[string]string{
		"agent_id":      agentID,
		"command":       command,
		"agent_command": agentCommand,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	resp, err := s.callRunnerRPC(r.Context(), runnerID, env, 65*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var result acp.UsageResult
	if len(resp.Payload) == 0 || json.Unmarshal(resp.Payload, &result) != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("invalid acp.usage response from runner %q", runnerID))
		return
	}
	if result.AgentID == "" {
		result.AgentID = agentID
	}
	s.updateACPUsage(r.Context(), runnerID, agentID, &result)
	writeJSON(w, http.StatusOK, result)
}

// updateACPUsage caches the latest usage result without bumping the config revision or
// broadcasting a full config sync (usage is read-only metadata and refreshes often).
func (s *Server) updateACPUsage(ctx context.Context, runnerID, agentID string, usage *acp.UsageResult) {
	s.acpMu.Lock()
	defer s.acpMu.Unlock()
	all, err := s.loadACPConfigs(ctx)
	if err != nil {
		return
	}
	changed := false
	for i := range all {
		if all[i].RunnerID == runnerID && all[i].AgentID == agentID {
			all[i].Usage = usage
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	_ = s.saveACPConfigs(ctx, all)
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
	// Keep the derived subagent profiles (`acp-<agent>`) in step with what is enabled.
	s.syncACPSubagentProfiles(ctx, next)
	_, _ = s.store.BumpConfigRev(ctx)
	s.BroadcastConfigSync(ctx)
	return nil
}
