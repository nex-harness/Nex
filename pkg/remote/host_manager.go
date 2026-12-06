package remote

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/nex-harness/nex/pkg/relay"
)

// RelayEndpoint defines a single relay server that the HostManager maintains an outbound control link to.
type RelayEndpoint struct {
	Name  string `json:"name,omitempty"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

// RelayEndpointStatus reports live connectivity for a single configured relay server.
type RelayEndpointStatus struct {
	Name      string `json:"name,omitempty"`
	URL       string `json:"url"`
	Connected bool   `json:"connected"`
	LastError string `json:"last_error,omitempty"`
}

// HostConfig stores persistent Remote Access settings for an intranet Nex Server.
type HostConfig struct {
	Enabled             bool            `json:"enabled"`
	HostName            string          `json:"host_name"`
	RelayURL            string          `json:"relay_url"`
	RelayToken          string          `json:"relay_token,omitempty"`
	Relays              []RelayEndpoint `json:"relays,omitempty"`
	DirectURLs          []string        `json:"direct_urls,omitempty"`
	PreferLAN           bool            `json:"prefer_lan"`
	TSNetEnabled        bool            `json:"tsnet_enabled"`
	TSNetControlURL     string          `json:"tsnet_control_url,omitempty"`
	TSNetHostname       string          `json:"tsnet_hostname,omitempty"`
	TSNetDownloadMirror string          `json:"tsnet_download_mirror,omitempty"`
}

// EffectiveRelays returns the deduplicated list of configured relays (combining legacy RelayURL + Relays).
func (c HostConfig) EffectiveRelays() []RelayEndpoint {
	var out []RelayEndpoint
	seen := make(map[string]bool)
	add := func(name, rawURL, token string) {
		u := strings.TrimRight(strings.TrimSpace(rawURL), "/")
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, RelayEndpoint{
			Name:  strings.TrimSpace(name),
			URL:   u,
			Token: strings.TrimSpace(token),
		})
	}
	if len(c.Relays) > 0 {
		for _, r := range c.Relays {
			add(r.Name, r.URL, r.Token)
		}
	}
	if strings.TrimSpace(c.RelayURL) != "" {
		add("", c.RelayURL, c.RelayToken)
	}
	return out
}

// DefaultHostConfig returns sensible defaults for Remote Access.
func DefaultHostConfig() HostConfig {
	hostName, _ := os.Hostname()
	if strings.TrimSpace(hostName) == "" {
		hostName = "Nex Host"
	}
	return HostConfig{
		Enabled:   false,
		HostName:  hostName,
		PreferLAN: true,
	}
}

// HostStatus summarizes live remote-access identity, connectivity, and reachability.
type HostStatus struct {
	NodeID           string                `json:"node_id"`
	Fingerprint      string                `json:"fingerprint"`
	ShortFingerprint string                `json:"short_fingerprint"`
	Enabled          bool                  `json:"enabled"`
	HostName         string                `json:"host_name"`
	RelayURL         string                `json:"relay_url"`
	RelayConnected   bool                  `json:"relay_connected"`
	LastRelayError   string                `json:"last_relay_error,omitempty"`
	Relays           []RelayEndpointStatus `json:"relays,omitempty"`
	DirectURLs       []string              `json:"direct_urls"`
	LANURLs          []string              `json:"lan_urls"`
	LANAddresses     []LANAddress          `json:"lan_addresses"`
	LoopbackOnly     bool                  `json:"loopback_only"` // main listener is 127.0.0.1-only and no LAN port is open
	ActiveTunnels    int                   `json:"active_tunnels"`
	SystemTailscale  SystemTailscaleStatus `json:"system_tailscale"`
	TSNet            TSNetSidecarStatus    `json:"tsnet"`
	Config           HostConfig            `json:"config"`
}

// PairingSession is returned by POST /api/v1/remote/pair/start to display QR codes / copyable URIs.
type PairingSession struct {
	PairURI          string   `json:"pair_uri"`
	Token            string   `json:"token"`
	ExpiresAt        int64    `json:"expires_at"`
	NodeID           string   `json:"node_id"`
	Fingerprint      string   `json:"fingerprint"`
	ShortFingerprint string   `json:"short_fingerprint"`
	HostName         string   `json:"host_name"`
	RelayURL         string   `json:"relay_url,omitempty"`
	DirectURLs       []string `json:"direct_urls,omitempty"`
	LANURLs          []string `json:"lan_urls,omitempty"`
}

// HostManagerOptions wires HostManager to Nex Server's handler and device authorization callback.
type HostManagerOptions struct {
	DataDir          string
	ListenPort       int
	LoopbackOnly     bool // ListenPort is bound to 127.0.0.1 only: advertise LAN/tailnet URLs only via SetLANPort
	Handler          http.Handler
	DeviceAuthorizer func(pubkeyFP string) (deviceID string, ok bool)
}

// HostManager owns the host's Ed25519 identity, pairing tokens, outbound relay link, and active tunnels.
type HostManager struct {
	dataDir    string
	identity   *Identity
	listenPort int
	lanPort    int // optional all-interfaces port advertised for LAN pairing (desktop LAN access)
	loopback   bool
	handler    http.Handler
	authorizer func(pubkeyFP string) (deviceID string, ok bool)
	tsnet      *TSNetHostRunner

	mu             sync.Mutex
	cfg            HostConfig
	relayCancel    context.CancelFunc
	relayConnected bool
	lastRelayErr   string
	relayStates    map[string]*RelayEndpointStatus
	pairingTokens  map[string]pairingGrant
	activeSessions map[string]map[*yamux.Session]struct{}
	closed         bool
}

// NewHostManager initializes HostManager and loads or creates the persistent identity keypair.
func NewHostManager(opts HostManagerOptions) (*HostManager, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("remote: DataDir is required")
	}
	idPath := filepath.Join(opts.DataDir, "remote_identity.json")
	id, err := LoadOrCreateIdentity(idPath, "")
	if err != nil {
		return nil, err
	}
	return &HostManager{
		dataDir:        opts.DataDir,
		identity:       id,
		listenPort:     opts.ListenPort,
		loopback:       opts.LoopbackOnly,
		handler:        opts.Handler,
		authorizer:     opts.DeviceAuthorizer,
		tsnet:          NewTSNetHostRunner(opts.DataDir),
		cfg:            DefaultHostConfig(),
		relayStates:    make(map[string]*RelayEndpointStatus),
		pairingTokens:  make(map[string]pairingGrant),
		activeSessions: make(map[string]map[*yamux.Session]struct{}),
	}, nil
}

// Identity returns the host's cryptographic identity.
func (m *HostManager) Identity() *Identity { return m.identity }

// ApplyConfig updates Remote Access settings and restarts or stops the outbound relay connection accordingly.
func (m *HostManager) ApplyConfig(cfg HostConfig) {
	if strings.TrimSpace(cfg.HostName) == "" {
		if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
			cfg.HostName = hn
		} else {
			cfg.HostName = "Nex Host"
		}
	}
	cfg.RelayURL = strings.TrimRight(strings.TrimSpace(cfg.RelayURL), "/")
	cfg.DirectURLs = cleanURLList(cfg.DirectURLs)
	effRelays := cfg.EffectiveRelays()
	cfg.Relays = effRelays
	if len(effRelays) > 0 {
		cfg.RelayURL = effRelays[0].URL
		cfg.RelayToken = effRelays[0].Token
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if m.relayCancel != nil {
		m.relayCancel()
		m.relayCancel = nil
	}
	m.relayConnected = false
	m.lastRelayErr = ""
	m.relayStates = make(map[string]*RelayEndpointStatus, len(effRelays))
	for _, r := range effRelays {
		m.relayStates[r.URL] = &RelayEndpointStatus{
			Name: r.Name,
			URL:  r.URL,
		}
	}
	m.cfg = cfg

	shouldRunRelay := cfg.Enabled && len(effRelays) > 0
	var relayCtx context.Context
	if shouldRunRelay {
		relayCtx, m.relayCancel = context.WithCancel(context.Background())
	}
	listenPort := m.listenPort
	m.mu.Unlock()

	if shouldRunRelay {
		for _, r := range effRelays {
			go m.runRelayLoop(relayCtx, r.URL, r.Token)
		}
	}

	// Priority rule: use system Tailscale if connected; only launch managed nex-tsnet sidecar fallback when absent.
	if m.tsnet != nil {
		sysTS := ProbeSystemTailscale(context.Background(), listenPort)
		if cfg.Enabled && cfg.TSNetEnabled && !sysTS.Running && listenPort > 0 && ProbeTSNetSidecar(m.dataDir).Installed {
			_ = m.tsnet.Start(TSNetHostOptions{
				DataDir:     m.dataDir,
				Hostname:    cfg.TSNetHostname,
				ControlURL:  cfg.TSNetControlURL,
				UpstreamURL: fmt.Sprintf("http://127.0.0.1:%d", listenPort),
				ListenPort:  listenPort,
			})
		} else {
			m.tsnet.Stop()
		}
	}
}

func (m *HostManager) syncAggregateRelayStatusLocked() {
	anyConnected := false
	firstErr := ""
	for _, st := range m.relayStates {
		if st.Connected {
			anyConnected = true
		}
		if firstErr == "" && st.LastError != "" {
			firstErr = st.LastError
		}
	}
	m.relayConnected = anyConnected
	if anyConnected {
		m.lastRelayErr = ""
	} else {
		m.lastRelayErr = firstErr
	}
}

func (m *HostManager) runRelayLoop(ctx context.Context, relayURL, relayToken string) {
	backoff := 500 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		if st, ok := m.relayStates[relayURL]; ok {
			st.Connected = true
			st.LastError = ""
		}
		m.syncAggregateRelayStatusLocked()
		m.mu.Unlock()

		err := relay.DialHostControl(ctx, relayURL, m.identity.NodeID, relayToken, func(connCtx context.Context, _ string, conn net.Conn) {
			_ = ServeTunnelConn(connCtx, conn, m.identity, m.handler, "relay", m.authorizePeer, m.trackSession)
		})

		if ctx.Err() != nil {
			m.mu.Lock()
			if st, ok := m.relayStates[relayURL]; ok {
				st.Connected = false
			}
			m.syncAggregateRelayStatusLocked()
			m.mu.Unlock()
			return
		}

		m.mu.Lock()
		if st, ok := m.relayStates[relayURL]; ok {
			st.Connected = false
			if err != nil {
				st.LastError = err.Error()
			}
		}
		m.syncAggregateRelayStatusLocked()
		m.mu.Unlock()

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 10*time.Second {
			backoff *= 2
			if backoff > 10*time.Second {
				backoff = 10 * time.Second
			}
		}
	}
}

func (m *HostManager) authorizePeer(pubkeyFP string) (deviceID string, pairingOnly bool, allowed bool) {
	if m.authorizer != nil {
		if devID, ok := m.authorizer(pubkeyFP); ok {
			return devID, false, true
		}
	}
	if m.HasActivePairingToken() {
		return "", true, true
	}
	return "", false, false
}

func (m *HostManager) trackSession(pubkeyFP string, sess *yamux.Session) func() {
	m.mu.Lock()
	set := m.activeSessions[pubkeyFP]
	if set == nil {
		set = make(map[*yamux.Session]struct{})
		m.activeSessions[pubkeyFP] = set
	}
	set[sess] = struct{}{}
	m.mu.Unlock()

	return func() {
		m.mu.Lock()
		if cur := m.activeSessions[pubkeyFP]; cur != nil {
			delete(cur, sess)
			if len(cur) == 0 {
				delete(m.activeSessions, pubkeyFP)
			}
		}
		m.mu.Unlock()
	}
}

// StartPairing mints a single-use pairing token (default 5 min TTL) and returns a QR-ready PairingSession.
func (m *HostManager) StartPairing(ttl time.Duration) (PairingSession, error) {
	return m.StartPairingWithOptions(ttl, PairingOptions{})
}

// StartPairingForRelay mints a pairing session targeting a specific configured relay URL
// (falling back to the primary relay if overrideRelayURL is empty).
func (m *HostManager) StartPairingForRelay(ttl time.Duration, overrideRelayURL string) (PairingSession, error) {
	return m.StartPairingWithOptions(ttl, PairingOptions{RelayURL: overrideRelayURL})
}

// PairingOptions narrows what a pairing invite advertises. Nil URL slices mean "all candidates";
// non-nil slices keep only the listed candidates (unknown URLs are ignored).
type PairingOptions struct {
	RelayURL   string
	LANURLs    []string
	DirectURLs []string
}

// PairingEndpoints are the addresses granted to a device by a specific pairing invite.
type PairingEndpoints struct {
	LANURLs    []string
	DirectURLs []string
}

type pairingGrant struct {
	expiresAt time.Time
	endpoints PairingEndpoints
}

// StartPairingWithOptions mints a single-use pairing session advertising the selected endpoints.
func (m *HostManager) StartPairingWithOptions(ttl time.Duration, opts PairingOptions) (PairingSession, error) {
	overrideRelayURL := opts.RelayURL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	rawTok := make([]byte, 24)
	if _, err := rand.Read(rawTok); err != nil {
		return PairingSession{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(rawTok)
	exp := time.Now().Add(ttl)

	m.mu.Lock()
	m.pruneExpiredTokensLocked(time.Now())
	cfg := m.cfg
	listenPort := m.listenPort
	lanPort := m.lanDiscoveryPortLocked()
	m.mu.Unlock()

	var lanURLs []string
	if cfg.PreferLAN && lanPort > 0 {
		lanURLs = DiscoverLANURLs(lanPort)
	}
	sysTS := ProbeSystemTailscale(context.Background(), lanPort)
	tsStatus := TSNetSidecarStatus{}
	if m.tsnet != nil {
		tsStatus = m.tsnet.Status()
	}
	mergedDirect := append([]string(nil), cfg.DirectURLs...)
	mergedDirect = append(mergedDirect, sysTS.SuggestedURLs...)
	if tsStatus.Running {
		mergedDirect = append(mergedDirect, buildTailnetURLs(tsStatus.DNSName, tsStatus.TailscaleIPs, listenPort)...)
		if tsStatus.ListenURL != "" {
			mergedDirect = append(mergedDirect, tsStatus.ListenURL)
		}
	}
	mergedDirect = cleanURLList(mergedDirect)
	if opts.LANURLs != nil {
		lanURLs = filterURLs(lanURLs, opts.LANURLs)
	}
	if opts.DirectURLs != nil {
		mergedDirect = filterURLs(mergedDirect, opts.DirectURLs)
	}

	m.mu.Lock()
	m.pairingTokens[token] = pairingGrant{
		expiresAt: exp,
		endpoints: PairingEndpoints{LANURLs: lanURLs, DirectURLs: mergedDirect},
	}
	m.mu.Unlock()

	chosenRelayURL := cfg.RelayURL
	chosenRelayToken := cfg.RelayToken
	if trimmed := strings.TrimRight(strings.TrimSpace(overrideRelayURL), "/"); trimmed != "" {
		chosenRelayURL = trimmed
		chosenRelayToken = ""
		for _, r := range cfg.EffectiveRelays() {
			if r.URL == trimmed {
				chosenRelayToken = r.Token
				break
			}
		}
	}

	inv := PairingInvite{
		Version:     1,
		NodeID:      m.identity.NodeID,
		Fingerprint: m.identity.Fingerprint,
		HostName:    cfg.HostName,
		Token:       token,
		RelayURL:    chosenRelayURL,
		RelayToken:  chosenRelayToken,
		DirectURLs:  mergedDirect,
		LANURLs:     lanURLs,
	}
	return PairingSession{
		PairURI:          EncodePairingURI(inv),
		Token:            token,
		ExpiresAt:        exp.UnixMilli(),
		NodeID:           m.identity.NodeID,
		Fingerprint:      m.identity.Fingerprint,
		ShortFingerprint: ShortFingerprint(m.identity.Fingerprint),
		HostName:         cfg.HostName,
		RelayURL:         chosenRelayURL,
		DirectURLs:       mergedDirect,
		LANURLs:          lanURLs,
	}, nil
}

// HasActivePairingToken reports whether an unexpired pairing window is currently open.
func (m *HostManager) HasActivePairingToken() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredTokensLocked(time.Now())
	return len(m.pairingTokens) > 0
}

// ConsumePairingToken validates and atomically consumes a single-use pairing token.
func (m *HostManager) ConsumePairingToken(token string) bool {
	_, ok := m.ConsumePairingGrant(token)
	return ok
}

// ConsumePairingGrant consumes a single-use pairing token and returns the endpoints its invite advertised.
func (m *HostManager) ConsumePairingGrant(token string) (PairingEndpoints, bool) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return PairingEndpoints{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredTokensLocked(time.Now())
	for k, g := range m.pairingTokens {
		if len(k) == len(trimmed) && subtle.ConstantTimeCompare([]byte(k), []byte(trimmed)) == 1 {
			delete(m.pairingTokens, k)
			return g.endpoints, true
		}
	}
	return PairingEndpoints{}, false
}

func (m *HostManager) pruneExpiredTokensLocked(now time.Time) {
	for k, g := range m.pairingTokens {
		if now.After(g.expiresAt) {
			delete(m.pairingTokens, k)
		}
	}
}

// DisconnectDevice immediately tears down all active yamux tunnels belonging to pubkeyFP.
func (m *HostManager) DisconnectDevice(pubkeyFP string) {
	if strings.TrimSpace(pubkeyFP) == "" {
		return
	}
	m.mu.Lock()
	var toClose []*yamux.Session
	if set := m.activeSessions[pubkeyFP]; set != nil {
		for s := range set {
			toClose = append(toClose, s)
		}
	}
	m.mu.Unlock()

	for _, s := range toClose {
		_ = s.Close()
	}
}

// Status returns a snapshot of Remote Access configuration, identity, and connectivity.
func (m *HostManager) Status() HostStatus {
	m.mu.Lock()
	cfg := m.cfg
	connected := m.relayConnected
	lastErr := m.lastRelayErr
	listenPort := m.listenPort
	lanPort := m.lanDiscoveryPortLocked()
	active := 0
	for _, set := range m.activeSessions {
		active += len(set)
	}
	effRelays := cfg.EffectiveRelays()
	relayStatuses := make([]RelayEndpointStatus, 0, len(effRelays))
	for _, r := range effRelays {
		if st, ok := m.relayStates[r.URL]; ok {
			relayStatuses = append(relayStatuses, *st)
		} else {
			relayStatuses = append(relayStatuses, RelayEndpointStatus{Name: r.Name, URL: r.URL})
		}
	}
	m.mu.Unlock()

	lanAddrs := []LANAddress{}
	lanURLs := []string{}
	if cfg.PreferLAN && lanPort > 0 {
		if found := DiscoverLANAddresses(lanPort); len(found) > 0 {
			lanAddrs = found
		}
		for _, a := range lanAddrs {
			lanURLs = append(lanURLs, a.URL)
		}
	}
	sysTS := ProbeSystemTailscale(context.Background(), lanPort)
	tsStatus := TSNetSidecarStatus{}
	if m.tsnet != nil {
		tsStatus = m.tsnet.Status()
	}

	direct := append([]string(nil), cfg.DirectURLs...)
	direct = append(direct, sysTS.SuggestedURLs...)
	if tsStatus.Running {
		direct = append(direct, buildTailnetURLs(tsStatus.DNSName, tsStatus.TailscaleIPs, listenPort)...)
		if tsStatus.ListenURL != "" {
			direct = append(direct, tsStatus.ListenURL)
		}
	}
	direct = cleanURLList(direct)
	if direct == nil {
		direct = []string{}
	}
	return HostStatus{
		NodeID:           m.identity.NodeID,
		Fingerprint:      m.identity.Fingerprint,
		ShortFingerprint: ShortFingerprint(m.identity.Fingerprint),
		Enabled:          cfg.Enabled,
		HostName:         cfg.HostName,
		RelayURL:         cfg.RelayURL,
		RelayConnected:   connected,
		LastRelayError:   lastErr,
		Relays:           relayStatuses,
		DirectURLs:       direct,
		LANURLs:          lanURLs,
		LANAddresses:     lanAddrs,
		LoopbackOnly:     lanPort <= 0 && listenPort > 0,
		ActiveTunnels:    active,
		SystemTailscale:  sysTS,
		TSNet:            tsStatus,
		Config:           cfg,
	}
}

// SetLANPort sets the all-interfaces port advertised as LAN URLs. With 0, non-loopback hosts fall
// back to ListenPort while LoopbackOnly hosts advertise no LAN/tailnet URLs at all.
func (m *HostManager) SetLANPort(port int) {
	m.mu.Lock()
	m.lanPort = port
	m.mu.Unlock()
}

func (m *HostManager) lanDiscoveryPortLocked() int {
	if m.lanPort > 0 {
		return m.lanPort
	}
	if m.loopback {
		return 0
	}
	return m.listenPort
}

// ProbeTSNet returns live System Tailscale status plus managed nex-tsnet sidecar readiness.
func (m *HostManager) ProbeTSNet(ctx context.Context) (SystemTailscaleStatus, TSNetSidecarStatus) {
	m.mu.Lock()
	listenPort := m.listenPort
	m.mu.Unlock()
	sysTS := ProbeSystemTailscale(ctx, listenPort)
	tsStatus := TSNetSidecarStatus{}
	if m.tsnet != nil {
		tsStatus = m.tsnet.Status()
	}
	return sysTS, tsStatus
}

// InstallTSNet downloads the optional nex-tsnet sidecar and applies config if enabled & needed.
func (m *HostManager) InstallTSNet(ctx context.Context, downloadURLOrMirror string, hc *http.Client) (TSNetSidecarStatus, error) {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	if strings.TrimSpace(downloadURLOrMirror) == "" {
		downloadURLOrMirror = cfg.TSNetDownloadMirror
	}
	st, err := InstallTSNetSidecar(ctx, m.dataDir, downloadURLOrMirror, hc)
	if err != nil {
		return st, err
	}
	m.ApplyConfig(cfg)
	if m.tsnet != nil {
		return m.tsnet.Status(), nil
	}
	return st, nil
}

// UninstallTSNet stops any running managed nex-tsnet sidecar and removes its binary.
func (m *HostManager) UninstallTSNet() error {
	if m.tsnet != nil {
		m.tsnet.Stop()
	}
	return UninstallTSNetSidecar(m.dataDir)
}

// Close shuts down the outbound relay loop, sidecar, and all active remote tunnels.
func (m *HostManager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	if m.relayCancel != nil {
		m.relayCancel()
		m.relayCancel = nil
	}
	var toClose []*yamux.Session
	for _, set := range m.activeSessions {
		for s := range set {
			toClose = append(toClose, s)
		}
	}
	m.mu.Unlock()

	if m.tsnet != nil {
		m.tsnet.Stop()
	}
	for _, s := range toClose {
		_ = s.Close()
	}
	return nil
}
