package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/sysmetrics"
)

const runnerMetricsRPCTimeout = 3 * time.Second

// ServerPerformanceInfo summarizes the Control Plane Server process, host, and live hub counts.
type ServerPerformanceInfo struct {
	Version          string               `json:"version"`
	BuildSHA         string               `json:"build_sha,omitempty"`
	DeploymentMode   string               `json:"deployment_mode"` // "desktop_embedded" | "standalone"
	ConnectedClients int                  `json:"connected_clients"`
	OnlineRunners    int                  `json:"online_runners"`
	TotalRunners     int                  `json:"total_runners"`
	RunningSessions  int                  `json:"running_sessions"`
	TotalSessions    int                  `json:"total_sessions"`
	ActivePTYs       int                  `json:"active_ptys"`
	ActiveBrowsers   int                  `json:"active_browsers"`
	ActiveComputers  int                  `json:"active_computers"`
	Metrics          *sysmetrics.Snapshot `json:"metrics"`
}

// RunnerPerformanceInfo summarizes live resource usage and workload for a registered Runner node.
type RunnerPerformanceInfo struct {
	ID                      string                             `json:"id"`
	Name                    string                             `json:"name"`
	Hostname                string                             `json:"hostname,omitempty"`
	OS                      string                             `json:"os,omitempty"`
	Arch                    string                             `json:"arch,omitempty"`
	Version                 string                             `json:"version,omitempty"`
	BuildSHA                string                             `json:"build_sha,omitempty"`
	Color                   string                             `json:"color,omitempty"`
	Status                  string                             `json:"status"` // "online" | "offline"
	LastSeenAt              int64                              `json:"last_seen_at,omitempty"`
	LatencyMS               *int64                             `json:"latency_ms,omitempty"`
	SharedProcessWithServer bool                               `json:"shared_process_with_server,omitempty"`
	ActiveTurns             int                                `json:"active_turns"`
	ActiveSessions          int                                `json:"active_sessions"`
	ActivePTYs              int                                `json:"active_ptys"`
	ActiveBrowsers          int                                `json:"active_browsers"`
	Draining                bool                               `json:"draining,omitempty"`
	Unsupported             bool                               `json:"unsupported,omitempty"`
	Error                   string                             `json:"error,omitempty"`
	Environment             *protocol.RunnerEnvironmentProfile `json:"environment,omitempty"`
	Metrics                 *sysmetrics.Snapshot               `json:"metrics,omitempty"`
}

// SystemPerformanceResponse is returned by GET /api/v1/system/performance.
type SystemPerformanceResponse struct {
	SampledAt int64                   `json:"sampled_at"`
	Server    ServerPerformanceInfo   `json:"server"`
	Runners   []RunnerPerformanceInfo `json:"runners"`
}

func (s *Server) serverDeploymentMode() string {
	if s.cfg.IsDesktopEmbedded || s.cfg.OnRestartLocalRunner != nil {
		return "desktop_embedded"
	}
	return "standalone"
}

func (s *Server) ensureMetricsSampler() *sysmetrics.Sampler {
	if s.metricsSampler != nil {
		return s.metricsSampler
	}
	s.metricsSampler = sysmetrics.NewSampler()
	return s.metricsSampler
}

func (s *Server) handleSystemPerformance(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	ctx := r.Context()

	runnerList, err := s.store.ListRunners(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	sessions, _ := s.store.ListSessions(ctx, "", true)
	runningSessions := 0
	for _, sess := range sessions {
		if sess.Status == "running" {
			runningSessions++
		}
	}

	s.mu.RLock()
	onlineIDs := make(map[string]bool, len(s.runners))
	for id := range s.runners {
		onlineIDs[id] = true
	}
	metaByID := make(map[string]*runnerRuntimeMeta, len(s.runnerMeta))
	for id, m := range s.runnerMeta {
		if m != nil {
			cp := *m
			if m.LatencyMS != nil {
				lat := *m.LatencyMS
				cp.LatencyMS = &lat
			}
			if len(m.Capabilities) > 0 {
				cp.Capabilities = append([]string(nil), m.Capabilities...)
			}
			metaByID[id] = &cp
		}
	}
	connectedClients := len(s.clients)
	activePTYs := len(s.ptyToRunner)
	activeBrowsers := len(s.browserToRunner)
	activeComputers := len(s.computerToRunner)
	s.mu.RUnlock()

	serverSnap := s.ensureMetricsSampler().Sample(ctx)

	results := make([]RunnerPerformanceInfo, len(runnerList))
	var wg sync.WaitGroup

	for i := range runnerList {
		rec := runnerList[i]
		meta := metaByID[rec.ID]
		online := onlineIDs[rec.ID]

		info := RunnerPerformanceInfo{
			ID:         rec.ID,
			Name:       rec.Name,
			Hostname:   rec.Hostname,
			OS:         rec.OS,
			Arch:       rec.Arch,
			Version:    rec.Version,
			Color:      rec.Color,
			LastSeenAt: rec.LastSeenAt,
		}
		if meta != nil {
			if meta.BuildSHA != "" {
				info.BuildSHA = meta.BuildSHA
			}
			if meta.Version != "" {
				info.Version = meta.Version
			}
			if meta.LatencyMS != nil {
				lat := *meta.LatencyMS
				info.LatencyMS = &lat
			}
			if meta.Environment != nil {
				info.Environment = meta.Environment
			}
		}
		if !online {
			info.Status = "offline"
			results[i] = info
			continue
		}

		info.Status = "online"
		if meta != nil && len(meta.Capabilities) > 0 && !slices.Contains(meta.Capabilities, protocol.CapabilityMetricsV1) {
			info.Unsupported = true
			results[i] = info
			continue
		}

		results[i] = info
		wg.Add(1)
		go func(idx int, runnerID string) {
			defer wg.Done()
			reqEnv, err := protocol.NewEnvelope(protocol.TypeRunnerMetrics, protocol.RunnerMetricsPayload{Action: "sample"})
			if err != nil {
				results[idx].Error = err.Error()
				return
			}
			reply, rpcErr := s.callRunnerRPC(ctx, runnerID, reqEnv, runnerMetricsRPCTimeout)
			if rpcErr != nil {
				if errors.Is(rpcErr, context.DeadlineExceeded) {
					results[idx].Unsupported = true
				} else {
					results[idx].Error = rpcErr.Error()
				}
				return
			}
			var payload protocol.RunnerMetricsResultPayload
			if uErr := json.Unmarshal(reply.Payload, &payload); uErr != nil {
				results[idx].Error = uErr.Error()
				return
			}
			if payload.Error != "" {
				results[idx].Error = payload.Error
				return
			}
			results[idx].Metrics = payload.Metrics
			results[idx].ActiveTurns = payload.ActiveTurns
			results[idx].ActiveSessions = payload.ActiveSessions
			results[idx].ActivePTYs = payload.ActivePTYs
			results[idx].ActiveBrowsers = payload.ActiveBrowsers
			results[idx].Draining = payload.Draining
			if serverSnap != nil && payload.Metrics != nil && payload.Metrics.PID == serverSnap.PID &&
				(runnerID == "run_desktop_embedded" || (payload.Metrics.Hostname != "" && payload.Metrics.Hostname == serverSnap.Hostname)) {
				results[idx].SharedProcessWithServer = true
			}
		}(i, rec.ID)
	}

	wg.Wait()

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Status != results[j].Status {
			return results[i].Status == "online"
		}
		if results[i].SharedProcessWithServer != results[j].SharedProcessWithServer {
			return results[i].SharedProcessWithServer
		}
		return strings.ToLower(results[i].Name) < strings.ToLower(results[j].Name)
	})

	resp := SystemPerformanceResponse{
		SampledAt: time.Now().UnixMilli(),
		Server: ServerPerformanceInfo{
			Version:          s.cfg.Version,
			BuildSHA:         s.cfg.BuildSHA,
			DeploymentMode:   s.serverDeploymentMode(),
			ConnectedClients: connectedClients,
			OnlineRunners:    len(onlineIDs),
			TotalRunners:     len(runnerList),
			RunningSessions:  runningSessions,
			TotalSessions:    len(sessions),
			ActivePTYs:       activePTYs,
			ActiveBrowsers:   activeBrowsers,
			ActiveComputers:  activeComputers,
			Metrics:          serverSnap,
		},
		Runners: results,
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSystemPerformanceGC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	var body struct {
		Target   string `json:"target"` // "server" | "runner"
		RunnerID string `json:"runner_id,omitempty"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	target := strings.ToLower(strings.TrimSpace(body.Target))
	if target == "" {
		target = "server"
	}

	switch target {
	case "server":
		snap := s.ensureMetricsSampler().TriggerGC(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"target":  "server",
			"metrics": snap,
		})
	case "runner":
		runnerID := strings.TrimSpace(body.RunnerID)
		if runnerID == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("runner_id is required"))
			return
		}
		reqEnv, err := protocol.NewEnvelope(protocol.TypeRunnerMetrics, protocol.RunnerMetricsPayload{Action: "gc"})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		reply, rpcErr := s.callRunnerRPC(r.Context(), runnerID, reqEnv, 10*time.Second)
		if rpcErr != nil {
			writeErr(w, http.StatusBadGateway, rpcErr)
			return
		}
		var payload protocol.RunnerMetricsResultPayload
		if uErr := json.Unmarshal(reply.Payload, &payload); uErr != nil {
			writeErr(w, http.StatusBadGateway, uErr)
			return
		}
		if payload.Error != "" {
			writeErr(w, http.StatusBadGateway, errors.New(payload.Error))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"target":    "runner",
			"runner_id": runnerID,
			"metrics":   payload.Metrics,
		})
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unsupported gc target %q", target))
	}
}
