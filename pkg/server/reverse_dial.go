package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/remote"
	"github.com/nex-harness/nex/pkg/store"
)

const (
	defaultReverseRunnerWatchdogInterval = 5 * time.Second
	defaultReverseRunnerOfflineGrace     = 15 * time.Second
	defaultReverseWakeMinSessionAge      = 2 * time.Second
)

type reverseDialWorker struct {
	targetID        string
	cancel          context.CancelFunc
	reconnectCh     chan struct{}
	done            chan struct{}
	sessCancel      context.CancelFunc
	sessConnectedAt time.Time
}

type reverseDialRuntimeState struct {
	Status          string
	LastError       string
	LastConnectedAt int64
	LatencyMS       int64
}

// reverseDialManager maintains background Server -> Runner active dial loops for every enabled
// reverse_dial_targets record with exponential backoff, TOFU fingerprint pinning, and hot reload.
type reverseDialManager struct {
	srv *Server

	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu      sync.Mutex
	workers map[string]*reverseDialWorker
	states  map[string]reverseDialRuntimeState
	started bool
	closed  bool

	// Optional overrides for deterministic tests; zero values fall back to defaults.
	runnerWatchdogInterval time.Duration
	runnerOfflineGrace     time.Duration
	wakeMinSessionAge      time.Duration
}

func (m *reverseDialManager) effectiveRunnerWatchdogInterval() time.Duration {
	if m.runnerWatchdogInterval > 0 {
		return m.runnerWatchdogInterval
	}
	return defaultReverseRunnerWatchdogInterval
}

func (m *reverseDialManager) effectiveRunnerOfflineGrace() time.Duration {
	if m.runnerOfflineGrace > 0 {
		return m.runnerOfflineGrace
	}
	return defaultReverseRunnerOfflineGrace
}

func (m *reverseDialManager) effectiveWakeMinSessionAge() time.Duration {
	if m.wakeMinSessionAge > 0 {
		return m.wakeMinSessionAge
	}
	return defaultReverseWakeMinSessionAge
}

func newReverseDialManager(s *Server) *reverseDialManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &reverseDialManager{
		srv:        s,
		baseCtx:    ctx,
		baseCancel: cancel,
		workers:    make(map[string]*reverseDialWorker),
		states:     make(map[string]reverseDialRuntimeState),
	}
}

func (m *reverseDialManager) Start() {
	m.mu.Lock()
	if m.started || m.closed {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()

	targets, err := m.srv.store.ListReverseDialTargets(m.baseCtx)
	if err != nil {
		return
	}
	for _, t := range targets {
		if t.Enabled {
			m.SyncTarget(t)
		}
	}
}

func (m *reverseDialManager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	workers := make([]*reverseDialWorker, 0, len(m.workers))
	for id, w := range m.workers {
		workers = append(workers, w)
		delete(m.workers, id)
	}
	m.mu.Unlock()

	m.baseCancel()
	for _, w := range workers {
		w.cancel()
	}
	for _, w := range workers {
		select {
		case <-w.done:
		case <-time.After(3 * time.Second):
		}
	}
}

func (m *reverseDialManager) SyncTarget(target store.ReverseDialTargetRecord) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if old, ok := m.workers[target.ID]; ok {
		old.cancel()
		delete(m.workers, target.ID)
	}
	if !target.Enabled || strings.TrimSpace(target.DialAddr) == "" {
		delete(m.states, target.ID)
		m.mu.Unlock()
		return
	}
	wCtx, wCancel := context.WithCancel(m.baseCtx)
	w := &reverseDialWorker{
		targetID:    target.ID,
		cancel:      wCancel,
		reconnectCh: make(chan struct{}, 1),
		done:        make(chan struct{}),
	}
	m.workers[target.ID] = w
	m.mu.Unlock()

	go m.dialLoop(wCtx, w, target.ID)
}

func (m *reverseDialManager) RemoveTarget(targetID string) {
	m.mu.Lock()
	old, ok := m.workers[targetID]
	if ok {
		delete(m.workers, targetID)
	}
	delete(m.states, targetID)
	m.mu.Unlock()
	if ok {
		old.cancel()
	}
}

// ReconnectNow restarts the active dial loop for targetID immediately (interrupting any active backoff or tunnel).
func (m *reverseDialManager) ReconnectNow(ctx context.Context, targetID string) error {
	target, err := m.srv.store.GetReverseDialTarget(ctx, targetID)
	if err != nil {
		return err
	}
	if !target.Enabled {
		target.Enabled = true
		if _, err := m.srv.store.UpsertReverseDialTarget(ctx, *target); err != nil {
			return err
		}
	}
	m.SyncTarget(*target)
	return nil
}

// NotifyTunnelUnhealthy tears down the active reverse-dial session for targetID when a
// runner WebSocket running over that tunnel fails keepalive/liveness probes (e.g., VPN
// connect/disconnect black-holing the TCP flow). The wsConnectedAt timestamp guards against
// accidentally tearing down a freshly-established replacement tunnel.
func (m *reverseDialManager) NotifyTunnelUnhealthy(targetID string, wsConnectedAt time.Time) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return
	}
	var cancelSess context.CancelFunc
	m.mu.Lock()
	if !m.closed {
		w := m.workers[targetID]
		if w != nil && w.sessCancel != nil && !w.sessConnectedAt.IsZero() {
			if wsConnectedAt.IsZero() || !w.sessConnectedAt.After(wsConnectedAt) {
				cancelSess = w.sessCancel
			}
		}
	}
	m.mu.Unlock()
	if cancelSess != nil {
		log.Printf("nex-server: reverse-dial target %s runner WebSocket probe failed; recycling tunnel to auto-reconnect", targetID)
		cancelSess()
	}
}

// WakeTarget nudges an existing reverse-dial worker to retry immediately without
// tearing down a freshly-established tunnel, recycles a stale/wedged "connected"
// tunnel whose runner is offline, or starts a worker if none exists. This is the
// preferred on-demand trigger from prompt/control dispatch paths.
func (m *reverseDialManager) WakeTarget(target store.ReverseDialTargetRecord) {
	if !target.Enabled || strings.TrimSpace(target.DialAddr) == "" {
		return
	}
	var cancelStale context.CancelFunc
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	w := m.workers[target.ID]
	alive := w != nil && !chanClosed(w.done)
	if alive {
		st := m.states[target.ID]
		if st.Status == "connected" && w.sessCancel != nil && !w.sessConnectedAt.IsZero() &&
			time.Since(w.sessConnectedAt) >= m.effectiveWakeMinSessionAge() {
			cancelStale = w.sessCancel
		}
		m.mu.Unlock()
		if cancelStale != nil {
			log.Printf("nex-server: reverse-dial target %s is connected while runner is offline; recycling tunnel on wake", target.ID)
			cancelStale()
		}
		select {
		case w.reconnectCh <- struct{}{}:
		default:
		}
		return
	}
	if w != nil {
		delete(m.workers, target.ID)
	}
	m.mu.Unlock()
	m.SyncTarget(target)
}

func chanClosed(ch chan struct{}) bool {
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (m *reverseDialManager) runtimeState(targetID string) (reverseDialRuntimeState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.states[targetID]
	return st, ok
}

func (m *reverseDialManager) setStatus(targetID, status, lastErr string, connectedAt, latencyMS int64) {
	m.mu.Lock()
	cur := m.states[targetID]
	cur.Status = status
	cur.LastError = lastErr
	if connectedAt > 0 {
		cur.LastConnectedAt = connectedAt
	}
	if latencyMS >= 0 {
		cur.LatencyMS = latencyMS
	}
	m.states[targetID] = cur
	m.mu.Unlock()

	_ = m.srv.store.UpdateReverseDialTargetStatus(context.Background(), targetID, status, lastErr, connectedAt)
}

func (m *reverseDialManager) dialLoop(ctx context.Context, w *reverseDialWorker, targetID string) {
	defer close(w.done)

	backoff := 200 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		target, err := m.srv.store.GetReverseDialTarget(ctx, targetID)
		if err != nil || target == nil || !target.Enabled || strings.TrimSpace(target.DialAddr) == "" {
			return
		}
		if m.srv.remoteMgr == nil || m.srv.remoteMgr.Identity() == nil {
			m.setStatus(targetID, "error", "server identity not initialized", 0, -1)
			select {
			case <-time.After(2 * time.Second):
				continue
			case <-ctx.Done():
				return
			}
		}

		m.setStatus(targetID, "connecting", "", 0, -1)
		secret, _ := m.srv.effectiveRunnerPairingSecret(ctx)
		attemptStart := time.Now()
		connectedAt := int64(0)

		sessCtx, sessCancel := context.WithCancel(ctx)
		m.mu.Lock()
		w.sessCancel = sessCancel
		w.sessConnectedAt = time.Time{}
		m.mu.Unlock()

		err = remote.DialReverseRunnerTunnel(sessCtx, remote.ReverseDialOptions{
			DialAddr:         target.DialAddr,
			ExpectedRunnerFP: target.ExpectedFP,
			Token:            secret,
			ServerIdentity:   m.srv.remoteMgr.Identity(),
			DialTimeout:      5 * time.Second,
			Handler:          m.srv.Handler(),
			TargetID:         target.ID,
			OnConnected: func(meta remote.ReverseTunnelMeta) {
				nowTime := time.Now()
				now := nowTime.UnixMilli()
				connectedAt = now
				latency := time.Since(attemptStart).Milliseconds()
				if latency < 0 {
					latency = 0
				}
				m.mu.Lock()
				if m.workers[targetID] == w {
					w.sessConnectedAt = nowTime
				}
				m.mu.Unlock()
				// TOFU pin runner Ed25519 fingerprint on first verified connection (if expected_fp is empty).
				_ = m.srv.store.PinReverseDialTargetIdentity(context.Background(), target.ID, meta.RunnerID, meta.RunnerFP)
				m.setStatus(target.ID, "connected", "", now, latency)
				log.Printf("nex-server: reverse-dial connected to %s (target=%s runner=%s fp=%s)", target.DialAddr, target.ID, meta.RunnerID, remote.ShortFingerprint(meta.RunnerFP))

				// Guard against silent tunnel/WS desync (e.g., VPN switch leaves a tunnel
				// claiming "connected" while the Runner WebSocket is offline): if the
				// bound runner stays offline past the grace window, recycle the tunnel so
				// the Runner's loopback proxy drops any stale session and reconnects.
				watchRunnerID := strings.TrimSpace(meta.RunnerID)
				if watchRunnerID == "" {
					watchRunnerID = strings.TrimSpace(target.RunnerID)
				}
				if watchRunnerID != "" {
					go m.watchRunnerLiveness(sessCtx, sessCancel, target.ID, target.DialAddr, watchRunnerID)
				}
			},
		})
		sessRecycled := sessCtx.Err() != nil && ctx.Err() == nil
		sessCancel()
		m.mu.Lock()
		if m.workers[targetID] == w {
			w.sessCancel = nil
			w.sessConnectedAt = time.Time{}
		}
		m.mu.Unlock()

		if ctx.Err() != nil {
			return
		}
		if connectedAt > 0 && time.Since(attemptStart) > 5*time.Second {
			backoff = 200 * time.Millisecond
		}
		if sessRecycled {
			backoff = 200 * time.Millisecond
			m.setStatus(targetID, "connecting", "tunnel recycled; reconnecting", 0, -1)
		} else if err != nil {
			m.setStatus(targetID, "error", err.Error(), 0, -1)
		} else {
			m.setStatus(targetID, "connecting", "tunnel closed; reconnecting", 0, -1)
		}

		select {
		case <-w.reconnectCh:
			backoff = 200 * time.Millisecond
		case <-time.After(backoff):
			if backoff < 10*time.Second {
				backoff *= 2
				if backoff > 10*time.Second {
					backoff = 10 * time.Second
				}
			}
		case <-ctx.Done():
			return
		}
	}
}

// watchRunnerLiveness ensures a connected reverse-dial tunnel cannot stay permanently
// wedged in "connected" while its bound runner WebSocket is offline (e.g., after a VPN
// toggle or stream drop). Once the runner has been offline continuously for
// runnerOfflineGrace, it cancels the tunnel session so dialLoop immediately redials.
func (m *reverseDialManager) watchRunnerLiveness(
	sessCtx context.Context,
	sessCancel context.CancelFunc,
	targetID, dialAddr, runnerID string,
) {
	ticker := time.NewTicker(m.effectiveRunnerWatchdogInterval())
	defer ticker.Stop()

	var offlineSince time.Time
	for {
		select {
		case <-sessCtx.Done():
			return
		case <-ticker.C:
			if m.srv.isRunnerOnline(runnerID) {
				offlineSince = time.Time{}
				continue
			}
			now := time.Now()
			if offlineSince.IsZero() {
				offlineSince = now
			}
			if now.Sub(offlineSince) >= m.effectiveRunnerOfflineGrace() {
				log.Printf("nex-server: reverse-dial target %s (%s) tunnel is connected but runner %s remained offline for %s; recycling tunnel to auto-reconnect", targetID, dialAddr, runnerID, now.Sub(offlineSince).Round(time.Second))
				sessCancel()
				return
			}
		}
	}
}

// normalizeReverseDialAddr ensures host:port formatting, defaulting port to 18090 if omitted.
func normalizeReverseDialAddr(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("dial_addr is required")
	}
	s = strings.TrimPrefix(s, "tcp://")
	s = strings.TrimPrefix(s, "tls://")
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimRight(s, "/")
	if host, port, err := net.SplitHostPort(s); err == nil {
		if strings.TrimSpace(host) == "" {
			return "", errors.New("dial_addr host is required")
		}
		p, pErr := strconv.Atoi(port)
		if pErr != nil || p <= 0 || p > 65535 {
			return "", fmt.Errorf("invalid dial_addr port %q", port)
		}
		return net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(p)), nil
	}
	// Bare host or IP without port -> default to 18090
	host := strings.Trim(s, "[]")
	if host == "" {
		return "", errors.New("dial_addr host is required")
	}
	return net.JoinHostPort(host, strconv.Itoa(remote.DefaultReverseListenPort)), nil
}

type reverseDialTargetAPIView struct {
	store.ReverseDialTargetRecord
	LatencyMS int64 `json:"latency_ms,omitempty"`
}

func (s *Server) handleReverseDialTargets(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListReverseDialTargets(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		out := make([]reverseDialTargetAPIView, 0, len(list))
		for _, item := range list {
			view := reverseDialTargetAPIView{ReverseDialTargetRecord: item}
			if s.reverseDial != nil {
				if st, ok := s.reverseDial.runtimeState(item.ID); ok {
					if st.Status != "" {
						view.LastStatus = st.Status
					}
					view.LastError = st.LastError
					if st.LastConnectedAt > 0 {
						view.LastConnectedAt = st.LastConnectedAt
					}
					view.LatencyMS = st.LatencyMS
				}
			}
			out = append(out, view)
		}
		writeJSON(w, http.StatusOK, out)

	case http.MethodPost:
		var body struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			RunnerID    string `json:"runner_id"`
			SSHTargetID string `json:"ssh_target_id"`
			DialAddr    string `json:"dial_addr"`
			ExpectedFP  string `json:"expected_fp"`
			Enabled     *bool  `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		addr, err := normalizeReverseDialAddr(body.DialAddr)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		enabled := true
		if body.Enabled != nil {
			enabled = *body.Enabled
		}
		rec := store.ReverseDialTargetRecord{
			ID:          strings.TrimSpace(body.ID),
			Name:        strings.TrimSpace(body.Name),
			RunnerID:    strings.TrimSpace(body.RunnerID),
			SSHTargetID: strings.TrimSpace(body.SSHTargetID),
			DialAddr:    addr,
			ExpectedFP:  strings.ToLower(strings.TrimSpace(body.ExpectedFP)),
			Enabled:     enabled,
		}
		saved, err := s.store.UpsertReverseDialTarget(r.Context(), rec)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if s.reverseDial != nil {
			s.reverseDial.SyncTarget(saved)
		}
		writeJSON(w, http.StatusOK, saved)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleReverseDialTargetSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/runners/reverse-targets/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	id, action, _ := strings.Cut(rest, "/")
	if id == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	switch {
	case action == "" && r.Method == http.MethodDelete:
		if s.reverseDial != nil {
			s.reverseDial.RemoveTarget(id)
		}
		if err := s.store.DeleteReverseDialTarget(r.Context(), id); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": id})

	case action == "reconnect" && r.Method == http.MethodPost:
		if s.reverseDial == nil {
			writeErr(w, http.StatusServiceUnavailable, errors.New("reverse dial manager unavailable"))
			return
		}
		if err := s.reverseDial.ReconnectNow(r.Context(), id); err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *Server) handleRunnersIdentity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.remoteMgr == nil || s.remoteMgr.Identity() == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("server identity not initialized"))
		return
	}
	id := s.remoteMgr.Identity()
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":            id.NodeID,
		"fingerprint":        id.Fingerprint,
		"short_fingerprint":  remote.ShortFingerprint(id.Fingerprint),
		"default_listen_port": remote.DefaultReverseListenPort,
	})
}
