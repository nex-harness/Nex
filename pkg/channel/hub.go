package channel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/store"
)

const (
	bindCodeTTL        = 2 * time.Minute
	selectionTokenTTL  = 30 * time.Minute
	eventDedupeTTL     = 5 * time.Minute
	defaultStreamTick  = 1200 * time.Millisecond
)

type instanceRuntime struct {
	instanceID  string
	pluginID    string
	transport   string
	fingerprint string
	cancel      context.CancelFunc
	done        chan struct{}
}

type liveStatusEntry struct {
	status    string
	lastError string
	updatedAt int64
}

type bindCodeEntry struct {
	instanceID string
	expiresAt  time.Time
}

type selectionTokenEntry struct {
	instanceID string
	chatKey    string
	action     string
	values     []string // index -> option value
	meta       map[string]any
	createdAt  time.Time
	expiresAt  time.Time
	used       bool
}

// Hub orchestrates all configured IM channel bot instances, host-managed transports,
// binding/authorization, command routing, and real-time session event projection.
type Hub struct {
	store      *store.Store
	plugins    *appplugin.Host
	bridge     SessionBridge
	httpClient *http.Client

	streamFlushInterval time.Duration

	mu           sync.RWMutex
	closed       bool
	runtimes     map[string]*instanceRuntime
	liveStatus   map[string]liveStatusEntry
	bindCodes    map[string]bindCodeEntry
	tokens       map[string]*selectionTokenEntry
	seenEvents   map[string]int64
	projections  map[string]*sessionProjection // key: instanceID + "\x00" + chatKey
	sessionIndex map[string]map[string]bool    // sessionID -> set of projection keys

	reconcileMu  sync.Mutex
	reconcileGen map[string]uint64
}

// NewHub creates a Channel Hub wired to the server store, appplugin host, and session bridge.
func NewHub(st *store.Store, plugins *appplugin.Host, bridge SessionBridge, hc *http.Client) *Hub {
	if hc == nil {
		hc = &http.Client{Timeout: 0} // per-request context deadlines control poll & API timeouts
	}
	h := &Hub{
		store:               st,
		plugins:             plugins,
		bridge:              bridge,
		httpClient:          hc,
		streamFlushInterval: defaultStreamTick,
		runtimes:            make(map[string]*instanceRuntime),
		liveStatus:          make(map[string]liveStatusEntry),
		bindCodes:           make(map[string]bindCodeEntry),
		tokens:              make(map[string]*selectionTokenEntry),
		seenEvents:          make(map[string]int64),
		projections:         make(map[string]*sessionProjection),
		sessionIndex:        make(map[string]map[string]bool),
		reconcileGen:        make(map[string]uint64),
	}
	if bridge != nil {
		bridge.SubscribeSessionEvents("channel-hub", h.onSessionEvent)
	}
	return h
}

// SetStreamFlushInterval overrides the streaming edit throttle interval (useful for fast deterministic tests).
func (h *Hub) SetStreamFlushInterval(d time.Duration) {
	if d > 0 {
		h.mu.Lock()
		h.streamFlushInterval = d
		h.mu.Unlock()
	}
}

// Start reconciles all persisted enabled channel instances and starts their background transports.
func (h *Hub) Start(ctx context.Context) error {
	return h.ReconcileAll(ctx)
}

// Close stops all active channel transports, unsubscribes from session events, and waits for clean exit.
func (h *Hub) Close() {
	if h == nil {
		return
	}
	if h.bridge != nil {
		h.bridge.UnsubscribeSessionEvents("channel-hub")
	}
	h.mu.Lock()
	h.closed = true
	active := make([]*instanceRuntime, 0, len(h.runtimes))
	for _, rt := range h.runtimes {
		active = append(active, rt)
	}
	h.runtimes = make(map[string]*instanceRuntime)
	projs := make([]*sessionProjection, 0, len(h.projections))
	for _, p := range h.projections {
		projs = append(projs, p)
	}
	h.projections = make(map[string]*sessionProjection)
	h.sessionIndex = make(map[string]map[string]bool)
	h.mu.Unlock()

	for _, p := range projs {
		p.stopTimers()
	}
	for _, rt := range active {
		rt.cancel()
	}
	for _, rt := range active {
		<-rt.done
	}
}

// ListDrivers returns all installed plugins providing the "im.channel" capability.
func (h *Hub) ListDrivers(ctx context.Context) ([]DriverInfo, error) {
	list, err := h.store.ListAppPlugins(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DriverInfo, 0)
	for _, rec := range list {
		_, m, mErr := h.plugins.LoadPluginAndManifest(ctx, rec.ID)
		if mErr != nil || m == nil || !m.ProvidesCapability("im.channel") {
			continue
		}
		out = append(out, DriverInfo{
			ID:             rec.ID,
			Name:           m.Name,
			Version:        m.Version,
			Description:    m.Description,
			Icon:           m.Icon,
			Enabled:        rec.Enabled,
			Channel:        m.Channel,
			SettingsSchema: m.SettingsSchema,
			Permissions:    m.Permissions,
		})
	}
	return out, nil
}

// ListInstanceViews lists all channel bot instances enriched with driver info, binding counts, and live status.
func (h *Hub) ListInstanceViews(ctx context.Context) ([]InstanceView, error) {
	instances, err := h.store.ListChannelInstances(ctx)
	if err != nil {
		return nil, err
	}
	bindings, _ := h.store.ListChannelBindings(ctx, "")
	counts := make(map[string]int, len(instances))
	for _, b := range bindings {
		counts[b.InstanceID]++
	}
	out := make([]InstanceView, 0, len(instances))
	for _, inst := range instances {
		out = append(out, h.enrichInstanceView(ctx, inst, counts[inst.ID]))
	}
	return out, nil
}

// GetInstanceView returns a single enriched InstanceView, or nil if not found.
func (h *Hub) GetInstanceView(ctx context.Context, id string) (*InstanceView, error) {
	inst, err := h.store.GetChannelInstance(ctx, id)
	if err != nil || inst == nil {
		return nil, err
	}
	bindings, _ := h.store.ListChannelBindings(ctx, id)
	view := h.enrichInstanceView(ctx, *inst, len(bindings))
	return &view, nil
}

func (h *Hub) enrichInstanceView(ctx context.Context, inst store.ChannelInstanceRecord, bindingCount int) InstanceView {
	view := InstanceView{
		ChannelInstanceRecord: inst,
		BindingCount:          bindingCount,
		LiveStatus:            inst.LastStatus,
		LiveError:             inst.LastError,
	}
	if _, m, err := h.plugins.LoadPluginAndManifest(ctx, inst.PluginID); err == nil && m != nil {
		view.DriverName = m.Name
		if m.Channel != nil {
			view.Transports = append([]string(nil), m.Channel.Transports...)
			caps := m.Channel.Capabilities
			view.Capabilities = &caps
		}
	}
	h.mu.RLock()
	if st, ok := h.liveStatus[inst.ID]; ok {
		view.LiveStatus = st.status
		view.LiveError = st.lastError
	}
	h.mu.RUnlock()
	return view
}

func (h *Hub) setInstanceStatus(ctx context.Context, instanceID, status, lastErr string, eventAt int64) {
	now := time.Now().UnixMilli()
	h.mu.Lock()
	h.liveStatus[instanceID] = liveStatusEntry{
		status:    status,
		lastError: lastErr,
		updatedAt: now,
	}
	h.mu.Unlock()
	if h.store != nil {
		_ = h.store.UpdateChannelInstanceStatus(ctx, instanceID, status, lastErr, eventAt)
	}
}

// CreateBindCode generates a short-lived one-time `/bind <code>` token for instanceID.
func (h *Hub) CreateBindCode(ctx context.Context, instanceID string) (*BindCodeResult, error) {
	inst, err := h.store.GetChannelInstance(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	if inst == nil {
		return nil, fmt.Errorf("channel instance %q not found", instanceID)
	}
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, 6)
	for i := range buf {
		n, rErr := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if rErr != nil {
			return nil, rErr
		}
		buf[i] = alphabet[n.Int64()]
	}
	code := string(buf)
	exp := time.Now().Add(bindCodeTTL)

	h.mu.Lock()
	now := time.Now()
	for k, v := range h.bindCodes {
		if now.After(v.expiresAt) {
			delete(h.bindCodes, k)
		}
	}
	h.bindCodes[code] = bindCodeEntry{instanceID: instanceID, expiresAt: exp}
	h.mu.Unlock()

	return &BindCodeResult{
		InstanceID: instanceID,
		Code:       code,
		ExpiresAt:  exp.UnixMilli(),
	}, nil
}

func (h *Hub) consumeBindCode(instanceID, rawCode string) bool {
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	if code == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.bindCodes[code]
	if !ok {
		return false
	}
	if time.Now().After(entry.expiresAt) {
		delete(h.bindCodes, code)
		return false
	}
	if entry.instanceID != instanceID {
		return false
	}
	delete(h.bindCodes, code)
	return true
}

// TestInstance probes connectivity for an existing bot instance via its plugin's probe() export.
func (h *Hub) TestInstance(ctx context.Context, instanceID string) (*ProbeResult, error) {
	inst, err := h.store.GetChannelInstance(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	if inst == nil {
		return nil, fmt.Errorf("channel instance %q not found", instanceID)
	}
	secrets, err := h.store.DecryptChannelInstanceSecrets(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	raw, err := h.plugins.ExecChannelFn(ctx, inst.PluginID, inst.ID, inst.Config, secrets, "probe")
	if err != nil {
		return &ProbeResult{OK: false, Message: err.Error()}, nil
	}
	var res ProbeResult
	if b, mErr := json.Marshal(raw); mErr == nil {
		_ = json.Unmarshal(b, &res)
	}
	if !res.OK && res.Message == "" {
		res.Message = "probe returned ok=false"
	}
	return &res, nil
}

// ReconcileAll reconciles every persisted channel instance.
func (h *Hub) ReconcileAll(ctx context.Context) error {
	instances, err := h.store.ListChannelInstances(ctx)
	if err != nil {
		return err
	}
	for _, inst := range instances {
		_ = h.ReconcileInstance(ctx, inst.ID)
	}
	return nil
}

// ReconcileByPlugin reconciles all instances backed by pluginID (e.g. after plugin enable/disable/uninstall).
func (h *Hub) ReconcileByPlugin(ctx context.Context, pluginID string) {
	instances, err := h.store.ListChannelInstances(ctx)
	if err != nil {
		return
	}
	for _, inst := range instances {
		if inst.PluginID == pluginID {
			_ = h.ReconcileInstance(ctx, inst.ID)
		}
	}
}

// ReconcileInstance applies latest-wins lifecycle reconciliation for a single bot instance.
// Whenever connection identity (plugin, config, secrets, transport) changes, the previous
// polling/WS goroutine is canceled and awaited before starting the replacement.
func (h *Hub) ReconcileInstance(ctx context.Context, instanceID string) error {
	h.reconcileMu.Lock()
	h.reconcileGen[instanceID]++
	gen := h.reconcileGen[instanceID]
	h.reconcileMu.Unlock()

	isLatest := func() bool {
		h.reconcileMu.Lock()
		defer h.reconcileMu.Unlock()
		return h.reconcileGen[instanceID] == gen
	}

	h.mu.RLock()
	if h.closed {
		h.mu.RUnlock()
		return nil
	}
	h.mu.RUnlock()

	inst, err := h.store.GetChannelInstance(ctx, instanceID)
	if err != nil {
		return err
	}
	if !isLatest() {
		return nil
	}

	// Deleted or disabled -> stop any running transport.
	if inst == nil || !inst.Enabled {
		h.stopInstanceRuntime(instanceID)
		if inst != nil {
			h.setInstanceStatus(ctx, instanceID, "disabled", "", 0)
		}
		return nil
	}

	rec, m, err := h.plugins.LoadPluginAndManifest(ctx, inst.PluginID)
	if err != nil || rec == nil || !rec.Enabled || m == nil || !m.ProvidesCapability("im.channel") {
		h.stopInstanceRuntime(instanceID)
		errMsg := "channel driver plugin is unavailable or disabled"
		if err != nil {
			errMsg = err.Error()
		}
		h.setInstanceStatus(ctx, instanceID, "error", errMsg, 0)
		return nil
	}

	secrets, err := h.store.DecryptChannelInstanceSecrets(ctx, instanceID)
	if err != nil {
		h.stopInstanceRuntime(instanceID)
		h.setInstanceStatus(ctx, instanceID, "error", "decrypt secrets failed: "+err.Error(), 0)
		return err
	}

	transport := resolveInstanceTransport(inst, m)
	fp := computeInstanceFingerprint(inst.PluginID, m.Version, transport, inst.Config, secrets)

	h.mu.RLock()
	existing := h.runtimes[instanceID]
	h.mu.RUnlock()
	if existing != nil && existing.fingerprint == fp {
		return nil
	}
	if existing != nil {
		h.stopInstanceRuntime(instanceID)
		if !isLatest() {
			return nil
		}
	}

	// Best-effort command menu sync on startup.
	go func(instCopy store.ChannelInstanceRecord, secCopy map[string]string) {
		syncCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _, _ = h.plugins.ExecChannelFnOptional(syncCtx, instCopy.PluginID, instCopy.ID, instCopy.Config, secCopy, "syncCommands", DefaultMenuCommands())
	}(*inst, cloneStringMap(secrets))

	switch transport {
	case "http_poll":
		h.startInstanceRuntime(instanceID, inst.PluginID, transport, fp, func(runCtx context.Context) {
			h.runPollLoop(runCtx, *inst, m, secrets)
		})
	case "websocket":
		h.startInstanceRuntime(instanceID, inst.PluginID, transport, fp, func(runCtx context.Context) {
			h.runWSLoop(runCtx, *inst, m, secrets)
		})
	case "webhook":
		h.setInstanceStatus(ctx, instanceID, "webhook", "", 0)
	default:
		h.setInstanceStatus(ctx, instanceID, "idle", "driver declares no active transport", 0)
	}
	return nil
}

func (h *Hub) startInstanceRuntime(instanceID, pluginID, transport, fingerprint string, runner func(context.Context)) {
	runCtx, cancel := context.WithCancel(context.Background())
	rt := &instanceRuntime{
		instanceID:  instanceID,
		pluginID:    pluginID,
		transport:   transport,
		fingerprint: fingerprint,
		cancel:      cancel,
		done:        make(chan struct{}),
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		cancel()
		close(rt.done)
		return
	}
	h.runtimes[instanceID] = rt
	h.mu.Unlock()

	go func() {
		defer close(rt.done)
		defer func() {
			h.mu.Lock()
			if h.runtimes[instanceID] == rt {
				delete(h.runtimes, instanceID)
			}
			h.mu.Unlock()
		}()
		runner(runCtx)
	}()
}

func (h *Hub) stopInstanceRuntime(instanceID string) {
	h.mu.Lock()
	rt := h.runtimes[instanceID]
	if rt != nil {
		delete(h.runtimes, instanceID)
	}
	h.mu.Unlock()
	if rt != nil {
		rt.cancel()
		<-rt.done
	}
}

func resolveInstanceTransport(inst *store.ChannelInstanceRecord, m *appplugin.Manifest) string {
	if inst != nil && inst.Config != nil {
		if raw, ok := inst.Config["transport"].(string); ok {
			t := strings.ToLower(strings.TrimSpace(raw))
			if t != "" && m.Channel != nil && m.Channel.SupportsTransport(t) {
				return t
			}
		}
	}
	if m.Channel != nil && len(m.Channel.Transports) > 0 {
		return m.Channel.Transports[0]
	}
	return "webhook"
}

func computeInstanceFingerprint(pluginID, version, transport string, cfg map[string]any, secrets map[string]string) string {
	cfgBytes, _ := json.Marshal(cfg)
	secKeys := make([]string, 0, len(secrets))
	for k := range secrets {
		secKeys = append(secKeys, k)
	}
	sort.Strings(secKeys)
	var b strings.Builder
	b.WriteString(pluginID)
	b.WriteByte(0)
	b.WriteString(version)
	b.WriteByte(0)
	b.WriteString(transport)
	b.WriteByte(0)
	b.Write(cfgBytes)
	b.WriteByte(0)
	for _, k := range secKeys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(secrets[k])
		b.WriteByte(0)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func cloneStringMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (h *Hub) registerSelectionToken(instanceID, chatKey, action string, values []string, meta map[string]any) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, 6)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			buf[i] = 'a'
		} else {
			buf[i] = alphabet[n.Int64()]
		}
	}
	tok := string(buf)
	now := time.Now()
	h.mu.Lock()
	if len(h.tokens) > 256 {
		for k, v := range h.tokens {
			if now.After(v.expiresAt) {
				delete(h.tokens, k)
			}
		}
	}
	h.tokens[tok] = &selectionTokenEntry{
		instanceID: instanceID,
		chatKey:    chatKey,
		action:     action,
		values:     append([]string(nil), values...),
		meta:       meta,
		createdAt:  now,
		expiresAt:  now.Add(selectionTokenTTL),
	}
	h.mu.Unlock()
	return tok
}

func (h *Hub) lookupSelectionToken(tok string) *selectionTokenEntry {
	h.mu.RLock()
	entry := h.tokens[tok]
	h.mu.RUnlock()
	if entry == nil || time.Now().After(entry.expiresAt) {
		return nil
	}
	return entry
}

func (h *Hub) markEventSeen(instanceID, eventID string) bool {
	if strings.TrimSpace(eventID) == "" {
		return false
	}
	key := instanceID + "\x00" + eventID
	now := time.Now().UnixMilli()
	h.mu.Lock()
	defer h.mu.Unlock()
	if ts, ok := h.seenEvents[key]; ok && now-ts < eventDedupeTTL.Milliseconds() {
		return true
	}
	if len(h.seenEvents) > 1024 {
		for k, ts := range h.seenEvents {
			if now-ts >= eventDedupeTTL.Milliseconds() {
				delete(h.seenEvents, k)
			}
		}
	}
	h.seenEvents[key] = now
	return false
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
