package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/evanw/esbuild/pkg/api"
	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/channel"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/relay"
	"github.com/nex-harness/nex/pkg/remote"
	"github.com/nex-harness/nex/pkg/store"
	"github.com/nex-harness/nex/pkg/sysmetrics"
)

// RemoteMCPExecutor executes server-hosted MCP tool calls routed from Runners.
type RemoteMCPExecutor interface {
	CallTool(ctx context.Context, namespace, toolName string, args json.RawMessage) (json.RawMessage, error)
}

// Config configures the central Control Plane Server.
type Config struct {
	Store         *store.Store
	PairingSecret string          // Optional shared pairing token for Runner registration
	PublicBaseURL              string          // Advertised base URL for /llm-proxy/*
	ListenPort                 int             // Local TCP listen port for LAN URL advertisement
	RunnersDir                 string          // Optional directory containing prebuilt multi-platform nex-runner-<os>-<arch> binaries
	Version                    string          // Server build version string
	BuildSHA                   string          // Server short commit hash (exposed for debug/about diagnostics)
	ReleaseManifestURL         string          // Optional URL pointing to GitHub/Gitea Release manifest.json / version.json
	AppReleaseAPIURL           string          // Optional URL overriding GitHub Releases latest API for server/desktop update checks
	PluginCatalogURL           string          // Optional URL overriding https://api.nex.xnure.com/v1/plugins for marketplace catalog
	MagpieBaseURL              string          // Optional URL overriding http://127.0.0.1:3425/v1 for local Magpie detection/setup
	MinRunnerProtocolVersion   int             // Minimum runner protocol_version required (defaults to protocol.MinRunnerProtocolVersion)
	RequiredRunnerCapabilities []string        // Optional capabilities required for compatibility gating
	StaticFS                   fs.FS           // Optional embedded clients/web/dist filesystem
	HTTPClient    *http.Client    // Optional custom HTTP client (for tests / models.dev / proxy)
	RemoteMCP     RemoteMCPExecutor
	EnableRelay            bool                                            // Mount stateless zero-trust /relay/v1/* endpoints onto this server
	RelayToken             string                                          // Optional shared token protecting /relay/v1/*
	OnRestartLocalRunner   func(ctx context.Context) error                 // Optional hook registered by Desktop AllInOneInstance to hot-restart the embedded local runner
	LANAccessSupported     bool                                            // Desktop embedded server: allow opt-in 0.0.0.0 LAN listener guarded by a strong Web password
	IsDesktopEmbedded      bool                                            // True when running inside the Nex Desktop All-in-One process
}

type runnerConn struct {
	id              string
	ws              *websocket.Conn
	sendMu          sync.Mutex
	evicted         bool
	reverseTargetID string
	connectedAt     time.Time
	// ready is closed once runner.welcome has been written; dispatch paths wait on it
	// so no session/control frame is sent ahead of welcome.
	ready chan struct{}
}

func (rc *runnerConn) waitReady(ctx context.Context) error {
	if rc == nil || rc.ready == nil {
		return nil
	}
	select {
	case <-rc.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (rc *runnerConn) sendJSON(ctx context.Context, env protocol.Envelope) error {
	if rc == nil || rc.ws == nil {
		return nil
	}
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	rc.sendMu.Lock()
	defer rc.sendMu.Unlock()
	wCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return rc.ws.Write(wCtx, websocket.MessageText, b)
}

func (rc *runnerConn) sendBinary(ctx context.Context, frame []byte) error {
	rc.sendMu.Lock()
	defer rc.sendMu.Unlock()
	wCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return rc.ws.Write(wCtx, websocket.MessageBinary, frame)
}

type clientConn struct {
	id              string
	ws              *websocket.Conn
	sendMu          sync.Mutex
	subMu           sync.RWMutex
	subscribed      map[string]bool // session_id -> true; "*" means all root updates
	ptyAttached      map[string]bool // pty_id -> true
	browserAttached  map[string]bool // browser tab_id -> true
	computerAttached map[string]bool // computer stream_id -> true
	ctrlChainMu      sync.Mutex
	ctrlChain        chan struct{}
}

// goOrdered runs fn after previously queued deferred control dispatches for this client,
// preserving frame order without blocking the WebSocket read loop.
func (cc *clientConn) goOrdered(fn func()) {
	cc.ctrlChainMu.Lock()
	prev := cc.ctrlChain
	done := make(chan struct{})
	cc.ctrlChain = done
	cc.ctrlChainMu.Unlock()
	go func() {
		if prev != nil {
			<-prev
		}
		defer close(done)
		fn()
	}()
}

func (cc *clientConn) sendJSON(ctx context.Context, env protocol.Envelope) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	cc.sendMu.Lock()
	defer cc.sendMu.Unlock()
	wCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return cc.ws.Write(wCtx, websocket.MessageText, b)
}

func (cc *clientConn) sendBinary(ctx context.Context, frame []byte) error {
	cc.sendMu.Lock()
	defer cc.sendMu.Unlock()
	wCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return cc.ws.Write(wCtx, websocket.MessageBinary, frame)
}

// Server implements the Nex-v3 Central Control Plane (HTTP REST + WS Hub + LLM Proxy).
type Server struct {
	cfg       Config
	store     *store.Store
	mux          *http.ServeMux
	client       *http.Client
	streamClient *http.Client
	relay       *relay.Server
	remoteMgr   *remote.HostManager
	reverseDial *reverseDialManager

	acpMu            sync.Mutex
	mu               sync.RWMutex
	runners          map[string]*runnerConn
	runnerMeta       map[string]*runnerRuntimeMeta
	clients          map[string]*clientConn
	ptyToRunner      map[string]string
	browserToRunner  map[string]string
	computerToRunner map[string]string
	planNotifiedSess      map[string]bool
	titleFinalizedSess    map[string]bool
	titleInFlight         map[string]bool
	titleProviderOverride func(ctx context.Context, reqProvID, reqModelID string) (ai.Provider, string, string, error)
	pendingRPC       map[string]chan protocol.Envelope
	teamTasks        map[string]*teamTaskRoute
	teamChildIndex   map[string]string
	approvalRoutes   map[string]interactionRoute
	uiPromptRoutes   map[string]interactionRoute
	teamDisconnectGrace  time.Duration
	runnerConnectTimeout time.Duration
	runnerOnlineWaiters  map[string][]chan struct{}
	pendingPrompts       map[string]*pendingPromptDispatch
	promptAcks           map[string]*promptAckWaiter
	pendingHistorySync   map[string]bool
	inFlightHistorySync  map[string]*historySyncCall
	seenPrompts          map[string]int64
	teamStore          *teamStorage
	teamSweepStop      chan struct{}
	appPluginHost      *appplugin.Host
	appPluginSchedStop chan struct{}
	pluginOrch         *pluginPromptQueueState
	channelHub         *channel.Hub
	sessionSubMu       sync.RWMutex
	sessionSubs        map[string]func(sessionID string, ev store.SessionEvent)
	modelsCache        modelsDevCache
	pluginCatalogCache pluginCatalogCache
	releaseCache     releaseManifestCache
	appUpdateCache   appUpdateCache
	dlTokensMu       sync.Mutex
	dlTokens         map[string]time.Time

	lanMu   sync.Mutex
	lanSrv  *http.Server
	lanPort int
	lanErr  string

	backupMu sync.Mutex

	metricsSampler *sysmetrics.Sampler

	reconcileDelay           time.Duration
	abortFallbackTimeout     time.Duration
	promptAckTimeout         time.Duration
	latencyProbeInterval     time.Duration
	latencyProbeTimeout      time.Duration
	latencyProbeRetryTimeout time.Duration
}

const (
	defaultPromptAckTimeout = 8 * time.Second
	promptDedupeTTL         = 10 * time.Minute
)

// promptAckWaiter resolves a pending session.prompt delivery confirmation.
type promptAckWaiter struct {
	done chan struct{}
	err  string
}

// historySyncCall coalesces concurrent Server -> Runner history sync RPCs for a session.
type historySyncCall struct {
	done chan struct{}
	err  error
}

type sessionForkMeta struct {
	SourceSessionID string `json:"source_session_id,omitempty"`
	ForkAtTip       bool   `json:"fork_at_tip,omitempty"`
}

func forkMetaKVKey(sessionID string) string {
	return "session.fork_meta." + sessionID
}

func (s *Server) effectivePromptAckTimeout() time.Duration {
	if s.promptAckTimeout > 0 {
		return s.promptAckTimeout
	}
	return defaultPromptAckTimeout
}

// promptAlreadyAccepted deduplicates client prompt retries (same prompt_id) so a
// reconnect replay can never execute the same prompt twice.
func (s *Server) promptAlreadyAccepted(sessionID, promptID string) bool {
	if strings.TrimSpace(promptID) == "" {
		return false
	}
	key := sessionID + "\x00" + promptID
	now := time.Now().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seenPrompts == nil {
		s.seenPrompts = make(map[string]int64)
	}
	if ts, ok := s.seenPrompts[key]; ok && now-ts < promptDedupeTTL.Milliseconds() {
		return true
	}
	if len(s.seenPrompts) > 512 {
		for k, ts := range s.seenPrompts {
			if now-ts >= promptDedupeTTL.Milliseconds() {
				delete(s.seenPrompts, k)
			}
		}
	}
	s.seenPrompts[key] = now
	return false
}

// markHistorySyncNeeded records that the Server persisted a user message or forked history
// that the Runner has not yet received, so the next prompt syncs authoritative history first.
func (s *Server) markHistorySyncNeeded(sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	s.mu.Lock()
	if s.pendingHistorySync == nil {
		s.pendingHistorySync = make(map[string]bool)
	}
	s.pendingHistorySync[sessionID] = true
	s.mu.Unlock()
}

func (s *Server) takeHistorySyncNeeded(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.pendingHistorySync[sessionID] {
		return false
	}
	delete(s.pendingHistorySync, sessionID)
	return true
}

func (s *Server) saveSessionForkMeta(ctx context.Context, sessionID string, meta sessionForkMeta) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	if b, err := json.Marshal(meta); err == nil {
		_ = s.store.SetKVSetting(ctx, forkMetaKVKey(sessionID), string(b))
	}
}

func (s *Server) loadSessionForkMeta(ctx context.Context, sessionID string) (sessionForkMeta, bool) {
	if strings.TrimSpace(sessionID) == "" {
		return sessionForkMeta{}, false
	}
	raw, err := s.store.GetKVSetting(ctx, forkMetaKVKey(sessionID))
	if err != nil || strings.TrimSpace(raw) == "" {
		return sessionForkMeta{}, false
	}
	var meta sessionForkMeta
	if json.Unmarshal([]byte(raw), &meta) != nil {
		return sessionForkMeta{}, false
	}
	return meta, true
}

func (s *Server) clearSessionForkMeta(ctx context.Context, sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	_ = s.store.SetKVSetting(ctx, forkMetaKVKey(sessionID), "")
}

// resolvePromptAck resolves a pending prompt delivery waiter from a Runner reply
// (session.prompt_ack or a runner error frame). Returns true when consumed.
func (s *Server) resolvePromptAck(replyTo string, env protocol.Envelope) bool {
	if strings.TrimSpace(replyTo) == "" {
		return false
	}
	s.mu.Lock()
	waiter := s.promptAcks[replyTo]
	if waiter != nil {
		delete(s.promptAcks, replyTo)
	}
	s.mu.Unlock()
	if waiter == nil {
		return false
	}
	if env.Type == protocol.TypeError {
		var payload struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(env.Payload, &payload)
		waiter.err = strings.TrimSpace(payload.Error)
		if waiter.err == "" {
			waiter.err = "runner rejected prompt"
		}
	}
	close(waiter.done)
	return true
}

func (s *Server) dropPromptAck(promptEnvID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.promptAcks[promptEnvID]; !ok {
		return false
	}
	delete(s.promptAcks, promptEnvID)
	return true
}

func (s *Server) effectiveReconcileDelay() time.Duration {
	if s.reconcileDelay > 0 {
		return s.reconcileDelay
	}
	return 1500 * time.Millisecond
}

func (s *Server) effectiveAbortFallbackTimeout() time.Duration {
	if s.abortFallbackTimeout > 0 {
		return s.abortFallbackTimeout
	}
	return 3 * time.Second
}

// New constructs and wires a Control Plane Server.
func New(cfg Config) (*Server, error) {
	if cfg.Store == nil {
		return nil, errors.New("server: Store is required")
	}
	if strings.TrimSpace(cfg.PluginCatalogURL) == "" {
		cfg.PluginCatalogURL = strings.TrimSpace(os.Getenv("NEX_PLUGIN_CATALOG_URLS"))
	}
	if strings.TrimSpace(cfg.PluginCatalogURL) == "" {
		cfg.PluginCatalogURL = strings.TrimSpace(os.Getenv("NEX_PLUGIN_CATALOG_URL"))
	}
	if cfg.PluginCatalogURL == "" {
		cfg.PluginCatalogURL = defaultPluginCatalogURL
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Minute}
	}
	streamHC := cfg.HTTPClient
	if streamHC == nil {
		var tr *http.Transport
		if defTr, ok := http.DefaultTransport.(*http.Transport); ok && defTr != nil {
			tr = defTr.Clone()
			tr.ResponseHeaderTimeout = 60 * time.Second
		}
		streamHC = &http.Client{
			Transport: tr,
			Timeout:   0,
		}
	}

	s := &Server{
		cfg:              cfg,
		store:            cfg.Store,
		mux:              http.NewServeMux(),
		client:           hc,
		streamClient:     streamHC,
		runners:          make(map[string]*runnerConn),
		runnerMeta:       make(map[string]*runnerRuntimeMeta),
		clients:          make(map[string]*clientConn),
		ptyToRunner:      make(map[string]string),
		browserToRunner:  make(map[string]string),
		computerToRunner: make(map[string]string),
		planNotifiedSess: make(map[string]bool),
		titleFinalizedSess: make(map[string]bool),
		titleInFlight:    make(map[string]bool),
		pendingRPC:       make(map[string]chan protocol.Envelope),
		teamTasks:        make(map[string]*teamTaskRoute),
		teamChildIndex:   make(map[string]string),
		approvalRoutes:   make(map[string]interactionRoute),
		uiPromptRoutes:   make(map[string]interactionRoute),
		runnerOnlineWaiters: make(map[string][]chan struct{}),
		pendingPrompts:      make(map[string]*pendingPromptDispatch),
		promptAcks:          make(map[string]*promptAckWaiter),
		pendingHistorySync:  make(map[string]bool),
		inFlightHistorySync: make(map[string]*historySyncCall),
		seenPrompts:         make(map[string]int64),
		teamStore:          newTeamStorage(cfg.Store.DataDir()),
		teamSweepStop:      make(chan struct{}),
		appPluginHost:      appplugin.NewHost(cfg.Store, hc),
		metricsSampler:     sysmetrics.NewSampler(),
		appPluginSchedStop: make(chan struct{}),
		sessionSubs:        make(map[string]func(sessionID string, ev store.SessionEvent)),
	}
	go s.runAppPluginSchedulerLoop()
	go func() {
		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-s.teamSweepStop:
				return
			case now := <-ticker.C:
				s.teamStore.sweepExpired(now)
				go s.runMemoryMaintenanceTick(context.Background(), now)
			}
		}
	}()
	if cfg.EnableRelay {
		s.relay = relay.New(relay.Config{AuthToken: cfg.RelayToken})
	}

	ctx := context.Background()
	// Reset any stale 'online' runners persisted before a previous server restart/crash.
	_ = s.store.MarkAllRunnersOffline(ctx)
	prefs, _ := s.store.GetUserPreferences(ctx)
	_ = s.appPluginHost.SeedBuiltins(ctx, appplugin.DefaultBuiltins(prefs))
	_, _ = s.appPluginHost.MigrateLegacyPlugins(ctx)
	if acpCfgs, err := s.loadACPConfigs(ctx); err == nil {
		s.syncACPSubagentProfiles(ctx, acpCfgs)
	}
	_, _ = s.backfillExistingModelPricingAndCompact(ctx, s.localModelsDevCatalog())

	channelHC := cfg.HTTPClient
	if channelHC == nil {
		channelHC = &http.Client{Timeout: 0}
	}
	s.channelHub = channel.NewHub(cfg.Store, s.appPluginHost, s, channelHC)
	_ = s.channelHub.Start(ctx)
	s.initPluginOrchestration(ctx)

	s.registerRoutes()

	rm, err := remote.NewHostManager(remote.HostManagerOptions{
		DataDir:    cfg.Store.DataDir(),
		ListenPort:   cfg.ListenPort,
		LoopbackOnly: cfg.LANAccessSupported,
		Handler:      s.Handler(),
		DeviceAuthorizer: func(pubkeyFP string) (string, bool) {
			dev, dErr := cfg.Store.GetPairedDeviceByFP(context.Background(), pubkeyFP)
			if dErr != nil || dev == nil {
				return "", false
			}
			_ = cfg.Store.TouchPairedDevice(context.Background(), dev.ID, "relay")
			return dev.ID, true
		},
	})
	if err != nil {
		return nil, err
	}
	rcfg := remote.DefaultHostConfig()
	if rawCfg, gErr := cfg.Store.GetRemoteHostConfigJSON(ctx); gErr == nil && strings.TrimSpace(rawCfg) != "" {
		_ = json.Unmarshal([]byte(rawCfg), &rcfg)
	}
	rm.ApplyConfig(rcfg)
	s.remoteMgr = rm
	s.reverseDial = newReverseDialManager(s)
	s.reverseDial.Start()
	s.restoreLANAccess(ctx)

	return s, nil
}

// RemoteManager returns the server's zero-trust Remote Access coordinator.
func (s *Server) RemoteManager() *remote.HostManager {
	return s.remoteMgr
}

// Close releases background remote-access tunnels and relay links cleanly.
func (s *Server) Close() error {
	if s.teamSweepStop != nil {
		select {
		case <-s.teamSweepStop:
		default:
			close(s.teamSweepStop)
		}
	}
	if s.channelHub != nil {
		s.channelHub.Close()
	}
	if s.appPluginHost != nil {
		s.appPluginHost.Close()
	}
	if s.appPluginSchedStop != nil {
		select {
		case <-s.appPluginSchedStop:
		default:
			close(s.appPluginSchedStop)
		}
	}
	s.stopLANListener()
	if s.reverseDial != nil {
		s.reverseDial.Close()
	}
	if s.remoteMgr != nil {
		return s.remoteMgr.Close()
	}
	return nil
}

// Handler returns the root http.Handler for the server.
func (s *Server) Handler() http.Handler {
	return corsMiddleware(gzipMiddleware(s.authMiddleware(s.mux)))
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Nex-Device-Token, X-Backup-Password")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition, X-Backup-Encrypted")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// TranspilePluginTS compiles TypeScript plugin source into a self-contained JS bundle via pure-Go esbuild.
func TranspilePluginTS(sourceTS string) (compiledJS string, sha256Hex string, err error) {
	res := api.Transform(sourceTS, api.TransformOptions{
		Loader:            api.LoaderTS,
		Format:            api.FormatCommonJS,
		Target:            api.ES2020,
		MinifyWhitespace:  false,
		MinifyIdentifiers: false,
	})
	if len(res.Errors) > 0 {
		return "", "", fmt.Errorf("esbuild transform error: %s", res.Errors[0].Text)
	}
	js := string(res.Code)
	sum := sha256.Sum256(res.Code)
	return js, hex.EncodeToString(sum[:]), nil
}

// buildConfigSnapshot builds the configuration snapshot scoped to runnerID.
func (s *Server) buildConfigSnapshot(ctx context.Context, runnerID string) (*protocol.ConfigSnapshot, error) {
	rev, _ := s.store.GetConfigRev(ctx)
	providers, _ := s.store.ListProviders(ctx)
	providerAllowed := func(p store.ProviderRecord) bool {
		if len(p.AllowedRunnerIDs) == 0 || runnerID == "" {
			return true
		}
		for _, rid := range p.AllowedRunnerIDs {
			if rid == runnerID {
				return true
			}
		}
		return false
	}
	// Raw (pre-sanitization) records for providers this runner can see; config sync helpers
	// need the upstream base URLs that server_proxy rewriting hides.
	allowedProviders := make([]store.ProviderRecord, 0, len(providers))
	for _, p := range providers {
		if providerAllowed(p) {
			allowedProviders = append(allowedProviders, p)
		}
	}
	// Strip plaintext API keys for providers configured in server_proxy mode and exclude
	// providers that are restricted to other runners!
	sanitizedProviders := make([]store.ProviderRecord, 0, len(providers))
	visibleProviderIDs := make(map[string]bool, len(providers))
	for _, p := range providers {
		if !providerAllowed(p) {
			continue
		}
		visibleProviderIDs[p.ID] = true
		cp := p
		if cp.ProxyMode == "server_proxy" {
			cp.APIKey = "runner-proxy-token"
			cp.ExtraHeaders = nil
			cp.ProxyURL = ""
			if s.cfg.PublicBaseURL != "" {
				cp.BaseURL = strings.TrimRight(s.cfg.PublicBaseURL, "/") + "/llm-proxy/" + cp.ID
			}
		}
		sanitizedProviders = append(sanitizedProviders, cp)
	}

	allModels, _ := s.store.ListModels(ctx, "")
	models := make([]ai.ModelMeta, 0, len(allModels))
	for _, m := range allModels {
		if visibleProviderIDs[m.ProviderID] {
			models = append(models, m)
		}
	}
	profiles, profilesErr := s.store.ListAgentProfiles(ctx)
	allSkills, skillsErr := s.store.ListSkills(ctx)
	allPlugins, _ := s.store.ListPlugins(ctx)
	allWorkflows, _ := s.store.ListWorkflows(ctx)
	allMCP, _ := s.store.ListMCPServers(ctx)
	crons, _ := s.store.ListCronJobs(ctx, runnerID)

	matchesRunner := func(scope string, targets []string) bool {
		if scope == "" || scope == "global" || len(targets) == 0 {
			return true
		}
		for _, t := range targets {
			if t == runnerID {
				return true
			}
		}
		return false
	}

	var skills []store.SkillRecord
	for _, sk := range allSkills {
		if sk.Enabled && matchesRunner(sk.Scope, sk.TargetRunners) {
			skills = append(skills, sk)
		}
	}
	var plugins []store.PluginRecord
	for _, pl := range allPlugins {
		if pl.Enabled && matchesRunner(pl.Scope, pl.TargetRunners) {
			plugins = append(plugins, pl)
		}
	}
	var mcps []store.MCPServerRecord
	for _, m := range allMCP {
		if !m.Enabled && len(m.WorkspaceOverrides) == 0 {
			continue
		}
		cp := m
		if !store.MCPInstalledOnRunner(m, runnerID) {
			// Not installed here: optionally expose a credential-free relay entry routed via Server to an install runner.
			if !m.ShareRemote || m.HostMode == "server_hosted" {
				continue
			}
			cp.HostMode = store.MCPHostModeRunnerRelay
			cp.Command = ""
			cp.Args = nil
			cp.Env = nil
			cp.Headers = nil
			cp.URL = ""
			mcps = append(mcps, cp)
			continue
		}
		if cp.HostMode == "server_hosted" {
			// Never expose SaaS MCP credentials/env to remote runners
			cp.Command = ""
			cp.Args = nil
			cp.Env = nil
			cp.Headers = nil
			cp.URL = ""
		}
		mcps = append(mcps, cp)
	}

	allCreds, _ := s.store.ListCredentials(ctx)
	var creds []store.CredentialRecord
	for _, c := range allCreds {
		if !c.Enabled {
			continue
		}
		if len(c.TargetRunners) > 0 {
			if !matchesRunner("runner", c.TargetRunners) {
				continue
			}
		} else if c.Scope == "runner" {
			continue
		}
		creds = append(creds, s.store.DecryptCredentialForRunner(c, runnerID))
	}

	skillVisRules, _ := s.store.GetSkillVisibilityRules(ctx)
	mcpVisRules, _ := s.store.GetMCPVisibilityRules(ctx)
	memories, _ := s.store.ListMemoriesFiltered(ctx, store.MemoryListFilter{IncludeAll: true})
	prefs, _ := s.store.GetUserPreferences(ctx)
	var globalInstructions *string
	if prefs.GlobalInstructions != "" {
		gi := prefs.GlobalInstructions
		globalInstructions = &gi
	}
	iceServers := make([]protocol.ICEServerConfig, 0, len(prefs.DisplayICEServers))
	for _, srv := range prefs.DisplayICEServers {
		if len(srv.URLs) > 0 {
			iceServers = append(iceServers, protocol.ICEServerConfig{
				URLs:       srv.URLs,
				Username:   srv.Username,
				Credential: srv.Credential,
			})
		}
	}

	allAppPlugins, appPluginsErr := s.store.ListAppPlugins(ctx)
	pluginBundles := make([]protocol.PluginBundleSync, 0)
	appPluginAllowed := func(rec store.AppPluginRecord) bool {
		if rec.Scope == "" || rec.Scope == "global" || runnerID == "" {
			return true
		}
		for _, rid := range rec.AllowedRunnerIDs {
			if rid == runnerID {
				return true
			}
		}
		return false
	}
	for _, ap := range allAppPlugins {
		man, pErr := appplugin.ParseManifest(ap.ManifestJSON)
		hasRunnerTarget := sliceContainsFold(ap.Targets, appplugin.TargetRunner)
		if !hasRunnerTarget && pErr == nil {
			hasRunnerTarget = man.HasTarget(appplugin.TargetRunner) || len(man.ServerTools) > 0
		}
		if !hasRunnerTarget || !appPluginAllowed(ap) {
			continue
		}
		if s.appPluginHost != nil {
			if built, bErr := s.appPluginHost.BuildRunnerBundle(ctx, ap.ID); bErr == nil && built != nil {
				pluginBundles = append(pluginBundles, *built)
				continue
			}
		}
		var perms []string
		provides := ap.Provides
		if pErr == nil {
			perms = man.Permissions
			if len(provides) == 0 {
				provides = man.Provides
			}
		}
		pluginBundles = append(pluginBundles, protocol.PluginBundleSync{
			ID:          ap.ID,
			Name:        ap.Name,
			Version:     ap.Version,
			Runtime:     ap.Runtime,
			Builtin:     ap.Builtin,
			Provides:    provides,
			Permissions: perms,
			Enabled:     ap.Enabled,
			Config:      ap.Config,
		})
	}

	return &protocol.ConfigSnapshot{
		ConfigRev:            rev,
		ServerBaseURL:        s.cfg.PublicBaseURL,
		ACPAgents:             s.acpConfigs(ctx, runnerID),
		ACPAvailability:       s.acpAvailability(ctx),
		ACPAvailabilitySynced: true,
		Providers:             sanitizedProviders,
		Models:                models,
		AgentProfiles:         profiles,
		AgentProfilesSynced:   profilesErr == nil,
		Skills:               skills,
		SkillsSynced:         skillsErr == nil,
		SkillVisibilityRules: skillVisRules,
		Plugins:              plugins,
		PluginsSynced:        true,
		PluginBundles:        pluginBundles,
		PluginBundlesSynced:  appPluginsErr == nil,
		Workflows:            allWorkflows,
		MCPServers:           mcps,
		MCPVisibilityRules:   mcpVisRules,
		MCPVisibilitySynced:  true,
		CronJobs:             crons,
		CronJobsSynced:       true,
		Credentials:          creds,
		CredentialsSynced:    true,
		Memories:             memories,
		MemoriesSynced:       true,
		GlobalInstructions:   globalInstructions,
		ProviderOrder:        append([]string(nil), prefs.ProviderOrder...),
		ModelOrder:           prefs.ModelOrder,
		ModelOrderSynced:     true,
		MemorySettings: &protocol.MemoryConfigSync{
			AutoExtract:          prefs.MemoryAutoExtract,
			AutoDream:            prefs.MemoryAutoDream,
			ArchiveRetentionDays: prefs.MemoryArchiveRetentionDays,
			ProviderID:           prefs.MemoryProviderID,
			ModelID:              prefs.MemoryModelID,
		},
		BrowserSettings: &protocol.BrowserConfigSync{
			Enabled:        prefs.BrowserEnabled,
			Mode:           prefs.BrowserMode,
			Headless:       prefs.BrowserHeadless,
			ProfileMode:    prefs.BrowserProfileMode,
			AttachURL:      prefs.BrowserAttachURL,
			ExecutablePath: prefs.BrowserExecutablePath,
			DownloadMirror: prefs.BrowserDownloadMirror,
			AllowedDomains: prefs.BrowserAllowedDomains,
			BlockedDomains: prefs.BrowserBlockedDomains,
		},
		DisplaySettings: &protocol.DisplayConfigSync{
			ComputerEnabled:      prefs.ComputerEnabled,
			BrowserWebRTCEnabled: prefs.DisplayBrowserWebRTC,
			CodecPreference:      prefs.DisplayCodec,
			MaxFPS:               prefs.DisplayMaxFPS,
			MaxBitrateKbps:       prefs.DisplayMaxBitrateKbps,
			AutoScreenshot:       prefs.ComputerAutoScreenshot,
			ICEServers:           iceServers,
			DownloadMirror:       prefs.DisplayDownloadMirror,
		},
		ComputerSettings: &protocol.ComputerConfigSync{
			Enabled:        prefs.ComputerEnabled,
			Mode:           prefs.ComputerMode,
			MaxLongEdge:    prefs.ComputerMaxLongEdge,
			AutoScreenshot: prefs.ComputerAutoScreenshot,
			StreamFPS:      prefs.ComputerStreamFPS,
			StreamQuality:  prefs.ComputerStreamQuality,
		},
		MultimodalSettings: &protocol.MultimodalConfigSync{
			ImageMode:                  prefs.ImageMode,
			ImageDriver:                prefs.ImageDriver,
			ImageBaseURL:               prefs.ImageBaseURL,
			ImageAPIKey:                prefs.ImageAPIKey,
			ImageProviderID:            prefs.ImageProviderID,
			ImageModelID:               prefs.ImageModelID,
			ImageProviders:             prefs.ImageProviders,
			ActiveImageProviderID:      prefs.ActiveImageProviderID,
			ActiveImageModelID:         prefs.ActiveImageModelID,
			ImageACPAgents:             prefs.ImageACPAgents,
			ClassifierMode:             prefs.ClassifierMode,
			ClassifierDriver:           prefs.ClassifierDriver,
			ClassifierProviderID:       prefs.ClassifierProviderID,
			ClassifierModelID:          prefs.ClassifierModelID,
			ClassifierBaseURL:          prefs.ClassifierBaseURL,
			ClassifierAPIKey:           prefs.ClassifierAPIKey,
			ClassifierProviders:        prefs.ClassifierProviders,
			ActiveClassifierProviderID: prefs.ActiveClassifierProviderID,
			ActiveClassifierModelID:    prefs.ActiveClassifierModelID,
			JevAutoApproveEnabled:      prefs.JevAutoApproveEnabled,
			JevAutoRouterEnabled:       prefs.JevAutoRouterEnabled,
		},
		WebSearchSettings: buildWebSearchConfigSync(prefs, allowedProviders),
		GoalSettings: &protocol.GoalConfigSync{
			MaxRounds:                prefs.GoalMaxRounds,
			MaxTurnsPerRound:         prefs.GoalMaxTurnsPerRound,
			MaxConsecutiveNoProgress: prefs.GoalMaxConsecutiveNoProgress,
			VerifierProviderID:       prefs.GoalVerifierProviderID,
			VerifierModelID:          prefs.GoalVerifierModelID,
		},
		WorktreeSettings: buildWorktreeConfigSync(prefs),
		TurnLimits: &protocol.TurnLimitsConfigSync{
			ChatMaxTurns:     prefs.ChatMaxTurns,
			SubagentMaxTurns: prefs.SubagentMaxTurns,
			CronMaxTurns:     prefs.CronMaxTurns,
		},
	}, nil
}

// BroadcastConfigSync pushes the latest ConfigSnapshot to all online Runners.
func (s *Server) BroadcastConfigSync(ctx context.Context) {
	s.mu.RLock()
	conns := make([]*runnerConn, 0, len(s.runners))
	for _, rc := range s.runners {
		conns = append(conns, rc)
	}
	s.mu.RUnlock()

	for _, rc := range conns {
		snap, err := s.buildConfigSnapshot(ctx, rc.id)
		if err != nil {
			continue
		}
		env, err := protocol.NewEnvelope(protocol.TypeConfigSync, snap)
		if err == nil {
			env.RunnerID = rc.id
			_ = rc.sendJSON(ctx, env)
		}
	}
}

// broadcastMemoryDelta pushes only modified/tombstoned MemoryRecords to online Runners
// and signals connected Web clients to refresh, avoiding full ConfigSnapshot broadcast storms.
func (s *Server) broadcastMemoryDelta(ctx context.Context, records []store.MemoryRecord) {
	if len(records) > 0 {
		s.mu.RLock()
		conns := make([]*runnerConn, 0, len(s.runners))
		for _, rc := range s.runners {
			conns = append(conns, rc)
		}
		s.mu.RUnlock()

		for _, rc := range conns {
			env, err := protocol.NewEnvelope(protocol.TypeMemorySync, protocol.MemorySyncPayload{
				Action:  "delta",
				Records: records,
			})
			if err == nil {
				env.RunnerID = rc.id
				_ = rc.sendJSON(ctx, env)
			}
		}
	}
	if notifyEnv, err := protocol.NewEnvelope(protocol.TypeMemorySync, protocol.MemorySyncPayload{Action: "refresh"}); err == nil {
		s.broadcastToAllClients(ctx, notifyEnv)
	}
}

func (s *Server) callRunnerRPC(ctx context.Context, runnerID string, env protocol.Envelope, timeout time.Duration) (protocol.Envelope, error) {
	s.mu.RLock()
	rc := s.runners[runnerID]
	s.mu.RUnlock()
	if rc == nil {
		return protocol.Envelope{}, fmt.Errorf("runner %s is offline", runnerID)
	}
	if err := rc.waitReady(ctx); err != nil {
		return protocol.Envelope{}, err
	}
	if err := s.checkRunnerCompatible(ctx, runnerID); err != nil {
		return protocol.Envelope{}, err
	}
	if env.ID == "" {
		env.ID = "rpc_" + uuid.NewString()
	}
	ch := make(chan protocol.Envelope, 1)
	s.mu.Lock()
	s.pendingRPC[env.ID] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pendingRPC, env.ID)
		s.mu.Unlock()
	}()

	if err := rc.sendJSON(ctx, env); err != nil {
		return protocol.Envelope{}, err
	}

	rCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case resp := <-ch:
		return resp, nil
	case <-rCtx.Done():
		return protocol.Envelope{}, rCtx.Err()
	}
}

// FetchBlobFromAnyRunner attempts to pull a CAS blob from online Runners if Server doesn't have it cached yet.
func (s *Server) FetchBlobFromAnyRunner(ctx context.Context, hash string) ([]byte, string, error) {
	s.mu.RLock()
	runnerIDs := make([]string, 0, len(s.runners))
	for id := range s.runners {
		runnerIDs = append(runnerIDs, id)
	}
	s.mu.RUnlock()

	for _, rid := range runnerIDs {
		reqEnv, _ := protocol.NewEnvelope(protocol.TypeBlobFetch, protocol.BlobFetchPayload{Hash: hash})
		resp, err := s.callRunnerRPC(ctx, rid, reqEnv, 8*time.Second)
		if err != nil {
			continue
		}
		var bd protocol.BlobDataPayload
		if err := json.Unmarshal(resp.Payload, &bd); err == nil && bd.Error == "" && len(bd.Data) > 0 {
			// Cache fetched blob on server with addRefs=0; OptimizeStorage/reconciliation tracks live references.
			_, _, _ = s.store.PutBlob(ctx, bd.Data, bd.Mime, 0)
			return bd.Data, bd.Mime, nil
		}
	}
	return nil, "", fmt.Errorf("blob %s not found on server or online runners", hash)
}

// handleLLMProxy streams requests to upstream provider while injecting Server-held API keys.
func (s *Server) handleLLMProxy(w http.ResponseWriter, r *http.Request) {
	// Path pattern: /llm-proxy/{provider_id}/{rest...}
	trimmed := strings.TrimPrefix(r.URL.Path, "/llm-proxy/")
	provID, restPath, ok := strings.Cut(trimmed, "/")
	if !ok || provID == "" {
		http.Error(w, "invalid proxy path", http.StatusBadRequest)
		return
	}

	prov, err := s.store.GetProvider(r.Context(), provID)
	if err != nil || !prov.Enabled {
		http.Error(w, "provider not found or disabled", http.StatusNotFound)
		return
	}

	targetBaseURL := prov.BaseURL
	apiKey := prov.APIKey
	proxyURL := prov.ProxyURL
	extraHeaders := make(map[string]string, len(prov.ExtraHeaders))
	for k, v := range prov.ExtraHeaders {
		extraHeaders[k] = v
	}
	if prov.PluginID != "" && s.appPluginHost != nil {
		if resolved, rErr := s.appPluginHost.ResolveProviderRequest(r.Context(), prov.PluginID, ""); rErr == nil && resolved != nil {
			if strings.TrimSpace(resolved.BaseURL) != "" {
				targetBaseURL = strings.TrimSpace(resolved.BaseURL)
			}
			if strings.TrimSpace(resolved.APIKey) != "" {
				apiKey = strings.TrimSpace(resolved.APIKey)
			}
			if strings.TrimSpace(resolved.ProxyURL) != "" {
				proxyURL = strings.TrimSpace(resolved.ProxyURL)
			}
			for k, v := range resolved.Headers {
				if strings.TrimSpace(k) != "" {
					extraHeaders[k] = v
				}
			}
		}
	}

	targetURL := strings.TrimRight(targetBaseURL, "/") + "/" + strings.TrimLeft(restPath, "/")
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	upReq.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	upReq.Header.Set("Accept", r.Header.Get("Accept"))
	upReq.Header.Set("User-Agent", ai.DefaultUserAgent)
	if sid := ai.NormalizeSessionIDHeader(r.Header.Get(ai.HeaderSessionID)); sid != "" {
		upReq.Header.Set(ai.HeaderSessionID, sid)
	}
	if rid := ai.NormalizeRequestIDHeader(r.Header.Get(ai.HeaderRequestID)); rid != "" {
		upReq.Header.Set(ai.HeaderRequestID, rid)
	} else {
		upReq.Header.Set(ai.HeaderRequestID, ai.NewRequestID())
	}

	if prov.Driver == ai.DriverAnthropic {
		upReq.Header.Set("anthropic-version", "2023-06-01")
		if b := r.Header.Get("anthropic-beta"); b != "" {
			upReq.Header.Set("anthropic-beta", b)
		}
		if apiKey != "" {
			upReq.Header.Set("x-api-key", apiKey)
		}
	} else {
		if apiKey != "" {
			upReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
	}
	for k, v := range extraHeaders {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" || lk == "host" || lk == "content-length" {
			continue
		}
		upReq.Header.Set(k, v)
	}

	hc := s.streamClient
	if hc == nil {
		hc = s.client
	}
	if strings.TrimSpace(proxyURL) != "" {
		if proxiedHC, pErr := ai.HTTPClientWithProxy(hc, proxyURL); pErr == nil {
			hc = proxiedHC
		}
	}
	resp, err := hc.Do(upReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 16*1024)
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			_, _ = w.Write(buf[:n])
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rErr != nil {
			if !errors.Is(rErr, io.EOF) {
				return
			}
			break
		}
	}
}
