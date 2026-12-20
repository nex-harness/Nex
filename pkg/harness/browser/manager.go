package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
)

type StateCallback func(SessionStatePayload)
type BinaryCallback func(frame []byte)

// Manager owns Chromium lifecycle, CDP multiplexing, per-session tabs, screencast streaming,
// and human handoff coordination for a Runner node.
type Manager struct {
	dataDir  string
	runnerID string
	hc       *http.Client

	mu                  sync.Mutex
	backendMu           sync.Mutex // serializes backend launch/dial and shutdown
	cfg                 Config
	proc                *ManagedProcess
	cdp                 *CDPClient
	bridge              *BridgeServer
	tabsBySession       map[string][]*TabSession
	activeTabBySession  map[string]string
	tabsByID            map[string]*TabSession
	tabsByCDP           map[string]*TabSession
	tabsByTarget        map[string]*TabSession
	browserCtxBySession map[string]string
	downloadDir         string
	downloads           map[string]*DownloadEntry
	downloadOrder       []string
	lastUsedAt          time.Time

	handoff           *HandoffController
	onState           StateCallback
	onBinary          BinaryCallback
	onInstallProgress func(InstallProgress)
	stopCh            chan struct{}
	stopOnce          sync.Once
}

func (m *Manager) SetInstallProgressCallback(fn func(InstallProgress)) {
	m.mu.Lock()
	m.onInstallProgress = fn
	m.mu.Unlock()
}

func NewManager(dataDir, runnerID string, hc *http.Client, onState StateCallback, onHandoff func(HandoffState), onBinary BinaryCallback) *Manager {
	m := &Manager{
		dataDir:             dataDir,
		runnerID:            runnerID,
		hc:                  hc,
		cfg:                 DefaultConfig(),
		tabsBySession:       make(map[string][]*TabSession),
		activeTabBySession:  make(map[string]string),
		tabsByID:            make(map[string]*TabSession),
		tabsByCDP:           make(map[string]*TabSession),
		tabsByTarget:        make(map[string]*TabSession),
		browserCtxBySession: make(map[string]string),
		downloads:           make(map[string]*DownloadEntry),
		lastUsedAt:          time.Now(),
		onState:             onState,
		onBinary:            onBinary,
		stopCh:              make(chan struct{}),
	}
	m.handoff = NewHandoffController(func(st HandoffState) {
		if onHandoff != nil {
			onHandoff(st)
		}
		m.emitSessionState(st.SessionID)
	})
	go m.idleReapLoop()
	return m
}

func (m *Manager) Enabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Enabled
}

func (m *Manager) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

func (m *Manager) UpdateConfig(next Config) {
	if next.Mode == "" {
		next.Mode = ModeManagedCDP
	}
	if next.ProfileMode == "" {
		next.ProfileMode = ProfilePersistent
	}
	if next.IdleTimeout <= 0 {
		next.IdleTimeout = DefaultIdleTimeout
	}

	m.mu.Lock()
	restartNeeded := !next.Enabled ||
		m.cfg.Mode != next.Mode ||
		m.cfg.Headless != next.Headless ||
		m.cfg.ProfileMode != next.ProfileMode ||
		m.cfg.AttachURL != next.AttachURL ||
		m.cfg.ExecutablePath != next.ExecutablePath
	m.cfg = next
	m.mu.Unlock()

	if restartNeeded {
		m.shutdownBackend()
	}
}

func (m *Manager) SessionTool(sessionID, workDir string) tools.Tool {
	return &BrowserTool{
		mgr:       m,
		sessionID: sessionID,
		workDir:   workDir,
	}
}

func (m *Manager) Close() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.mu.Lock()
	br := m.bridge
	m.bridge = nil
	m.mu.Unlock()
	if br != nil {
		br.Close()
	}
	m.shutdownBackend()
}

// ensureBridge lazily starts the authenticated local WebSocket BridgeServer for extension_bridge mode.
func (m *Manager) ensureBridge() (*BridgeServer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bridge != nil {
		return m.bridge, nil
	}
	addr := strings.TrimSpace(os.Getenv("NEX_BROWSER_BRIDGE_ADDR"))
	if addr == "" {
		addr = DefaultBridgeListenAddr
	}
	tok := loadOrCreateBridgeToken(m.dataDir)
	br, err := NewBridgeServerWithToken(addr, tok)
	if err != nil {
		return nil, err
	}
	m.bridge = br
	return br, nil
}

func (m *Manager) idleReapLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.mu.Lock()
			hasProc := m.proc != nil || m.cdp != nil
			idleLimit := m.cfg.IdleTimeout
			if idleLimit <= 0 {
				idleLimit = DefaultIdleTimeout
			}
			stale := hasProc && time.Since(m.lastUsedAt) > idleLimit && !m.hasActiveStreamsOrHandoffLocked()
			m.mu.Unlock()
			if stale {
				m.shutdownBackend()
			}
		}
	}
}

func (m *Manager) hasActiveStreamsOrHandoffLocked() bool {
	for _, tab := range m.tabsByID {
		tab.mu.Lock()
		active := tab.streamActive
		tab.mu.Unlock()
		if active {
			return true
		}
	}
	for sid := range m.tabsBySession {
		if st := m.handoff.Current(sid); st != nil && st.State == "awaiting_human" {
			return true
		}
	}
	return false
}

// ActiveCount returns the number of active browser tabs (plus any awaiting human handoffs),
// allowing Runner self-update draining to detect live browser work.
func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := len(m.tabsByID)
	if count == 0 {
		for sid := range m.tabsBySession {
			if st := m.handoff.Current(sid); st != nil && st.State == "awaiting_human" {
				count++
			}
		}
	}
	return count
}

// CloseSession closes all browser tabs and disposes any ephemeral browser context
// associated with sessionID.
func (m *Manager) CloseSession(ctx context.Context, sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	m.handoff.Resolve(sessionID, false)

	m.mu.Lock()
	tabs := append([]*TabSession(nil), m.tabsBySession[sessionID]...)
	delete(m.tabsBySession, sessionID)
	delete(m.activeTabBySession, sessionID)
	for _, t := range tabs {
		delete(m.tabsByID, t.TabID)
		delete(m.tabsByCDP, t.CDPSessionID)
		delete(m.tabsByTarget, t.TargetID)
	}
	bctxID := m.browserCtxBySession[sessionID]
	delete(m.browserCtxBySession, sessionID)
	cdp := m.cdp
	m.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	for _, t := range tabs {
		t.setHumanControl(false)
		_ = t.StopScreencast(ctx)
		if cdp != nil {
			_ = cdp.Call(ctx, "", "Target.closeTarget", map[string]any{"targetId": t.TargetID}, nil)
		}
	}
	if bctxID != "" && cdp != nil {
		dCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = cdp.Call(dCtx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": bctxID}, nil)
		cancel()
	}
	m.emitSessionState(sessionID)
}

func (m *Manager) shutdownBackend() {
	m.backendMu.Lock()
	defer m.backendMu.Unlock()

	m.mu.Lock()
	cdp := m.cdp
	proc := m.proc
	oldTabs := make([]*TabSession, 0, len(m.tabsByID))
	for _, t := range m.tabsByID {
		oldTabs = append(oldTabs, t)
	}
	m.cdp = nil
	m.proc = nil
	m.tabsBySession = make(map[string][]*TabSession)
	m.activeTabBySession = make(map[string]string)
	m.tabsByID = make(map[string]*TabSession)
	m.tabsByCDP = make(map[string]*TabSession)
	m.tabsByTarget = make(map[string]*TabSession)
	m.browserCtxBySession = make(map[string]string)
	m.downloadDir = ""
	m.mu.Unlock()

	for _, t := range oldTabs {
		t.setHumanControl(false)
	}

	// Gracefully ask managed Chromium to flush profile data before closing the socket.
	// Never call Browser.close in attach_cdp mode (proc == nil) so we don't kill the user's external browser.
	if cdp != nil && proc != nil {
		bCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = cdp.Call(bCtx, "", "Browser.close", nil, nil)
		cancel()
	}
	if cdp != nil {
		cdp.Close()
	}
	if proc != nil {
		proc.Close()
	}
}

func (m *Manager) profileDir() string {
	if m.dataDir == "" {
		return ""
	}
	return filepath.Join(m.dataDir, "browser-profile")
}

func (m *Manager) ensureBackend(ctx context.Context) (*CDPClient, Config, error) {
	// Fast path: backend already connected and alive.
	m.mu.Lock()
	cfg := m.cfg
	if !cfg.Enabled {
		m.mu.Unlock()
		return nil, cfg, newError(ErrCapabilityUnsupported, "none", "Browser Use is disabled in Settings -> Browser")
	}
	if m.cdp != nil {
		select {
		case <-m.cdp.Closed():
			// Fall through to synchronized re-launch path below.
		default:
			m.lastUsedAt = time.Now()
			cdp := m.cdp
			m.mu.Unlock()
			return cdp, cfg, nil
		}
	}
	m.mu.Unlock()

	// Single-flight launch/dial under backendMu so concurrent requests never spawn duplicate Chromium instances.
	m.backendMu.Lock()
	defer m.backendMu.Unlock()

	m.mu.Lock()
	cfg = m.cfg
	if !cfg.Enabled {
		m.mu.Unlock()
		return nil, cfg, newError(ErrCapabilityUnsupported, "none", "Browser Use is disabled in Settings -> Browser")
	}
	if m.cdp != nil {
		select {
		case <-m.cdp.Closed():
			m.cdp = nil
			staleProc := m.proc
			m.proc = nil
			m.tabsBySession = make(map[string][]*TabSession)
			m.activeTabBySession = make(map[string]string)
			m.tabsByID = make(map[string]*TabSession)
			m.tabsByCDP = make(map[string]*TabSession)
			m.tabsByTarget = make(map[string]*TabSession)
			m.browserCtxBySession = make(map[string]string)
			m.mu.Unlock()
			if staleProc != nil {
				staleProc.Close()
			}
		default:
			m.lastUsedAt = time.Now()
			cdp := m.cdp
			m.mu.Unlock()
			return cdp, cfg, nil
		}
	} else {
		m.mu.Unlock()
	}

	var wsURL string
	var proc *ManagedProcess
	var err error

	if cfg.Mode == ModeAttachCDP {
		wsURL, err = DiscoverAttachWS(ctx, cfg.AttachURL)
		if err != nil {
			return nil, cfg, err
		}
	} else {
		execPath, _ := DiscoverBrowserForMode(m.dataDir, cfg.ExecutablePath, cfg.Headless)
		if execPath == "" {
			if !cfg.Headless && m.dataDir != "" {
				if hsBin, _ := findInstalledHeadlessShell(filepath.Join(m.dataDir, "browsers")); hsBin != "" {
					return nil, cfg, newError(ErrBackendUnavailable, "none",
						"only chrome-headless-shell is installed, which cannot run in headed mode; enable Headless Mode or install full Chrome/Chromium")
				}
			}
			return nil, cfg, newError(ErrBackendUnavailable, "none",
				"no Chrome/Chromium binary found on this Runner; install one in Settings -> Browser")
		}
		proc, wsURL, err = LaunchManaged(ctx, execPath, m.profileDir(), cfg.Headless)
		if err != nil {
			return nil, cfg, err
		}
	}

	cdp, err := DialCDP(ctx, wsURL)
	if err != nil {
		if proc != nil {
			proc.Close()
		}
		return nil, cfg, err
	}
	m.wireCDPEvents(cdp)
	// Best-effort target discovery so popups (target=_blank / window.open) and closed tabs stay synchronized.
	discCtx, discCancel := context.WithTimeout(ctx, 2*time.Second)
	_ = cdp.Call(discCtx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil)
	discCancel()

	m.mu.Lock()
	m.cdp = cdp
	m.proc = proc
	m.lastUsedAt = time.Now()
	m.mu.Unlock()
	return cdp, cfg, nil
}

func (m *Manager) wireCDPEvents(cdp *CDPClient) {
	cdp.OnEvent("Page.screencastFrame", func(cdpSessionID string, raw json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab == nil {
			return
		}
		tab.HandleScreencastFrame(raw, func(tabID string, jpeg []byte) {
			if m.onBinary != nil {
				m.onBinary(protocol.EncodeBrowserBinaryFrame(tabID, jpeg))
			}
		})
	})

	cdp.OnEvent("Runtime.consoleAPICalled", func(cdpSessionID string, raw json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab == nil {
			return
		}
		var ev struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		var parts []string
		for _, a := range ev.Args {
			if a.Description != "" {
				parts = append(parts, a.Description)
			} else if a.Value != nil {
				parts = append(parts, fmt.Sprint(a.Value))
			}
		}
		tab.pushConsole(ConsoleEntry{
			Level:     ev.Type,
			Text:      strings.Join(parts, " "),
			Timestamp: time.Now().UnixMilli(),
		})
	})

	cdp.OnEvent("Runtime.exceptionThrown", func(cdpSessionID string, raw json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab == nil {
			return
		}
		var ev struct {
			ExceptionDetails struct {
				Text      string `json:"text"`
				URL       string `json:"url"`
				Exception *struct {
					Description string `json:"description"`
					Value       any    `json:"value"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		msg := strings.TrimSpace(ev.ExceptionDetails.Text)
		if ev.ExceptionDetails.Exception != nil {
			if d := strings.TrimSpace(ev.ExceptionDetails.Exception.Description); d != "" {
				msg = d
			} else if ev.ExceptionDetails.Exception.Value != nil {
				msg = fmt.Sprint(ev.ExceptionDetails.Exception.Value)
			}
		}
		if msg == "" {
			msg = "Uncaught exception"
		}
		tab.pushConsole(ConsoleEntry{
			Level:     "error",
			Text:      msg,
			URL:       ev.ExceptionDetails.URL,
			Timestamp: time.Now().UnixMilli(),
		})
	})

	cdp.OnEvent("Network.requestWillBeSent", func(cdpSessionID string, raw json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab == nil {
			return
		}
		var ev struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
			Request   struct {
				URL    string `json:"url"`
				Method string `json:"method"`
			} `json:"request"`
		}
		if json.Unmarshal(raw, &ev) != nil || ev.RequestID == "" {
			return
		}
		tab.recordNetworkRequest(ev.RequestID, ev.Request.URL, ev.Request.Method, ev.Type)
	})

	cdp.OnEvent("Network.responseReceived", func(cdpSessionID string, raw json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab == nil {
			return
		}
		var ev struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
			Response  struct {
				URL    string `json:"url"`
				Status int    `json:"status"`
			} `json:"response"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		reqInfo, _ := tab.lookupNetworkRequest(ev.RequestID, true)
		reqURL := ev.Response.URL
		if reqURL == "" {
			reqURL = reqInfo.URL
		}
		resType := ev.Type
		if resType == "" {
			resType = reqInfo.Type
		}
		tab.pushNetwork(NetworkEntry{
			URL:       reqURL,
			Method:    reqInfo.Method,
			Status:    ev.Response.Status,
			Type:      resType,
			Timestamp: time.Now().UnixMilli(),
		})
	})

	cdp.OnEvent("Network.loadingFailed", func(cdpSessionID string, raw json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab == nil {
			return
		}
		var ev struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
			ErrorText string `json:"errorText"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		reqInfo, _ := tab.lookupNetworkRequest(ev.RequestID, true)
		resType := ev.Type
		if resType == "" {
			resType = reqInfo.Type
		}
		tab.pushNetwork(NetworkEntry{
			URL:       reqInfo.URL,
			Method:    reqInfo.Method,
			ErrorText: ev.ErrorText,
			Type:      resType,
			Timestamp: time.Now().UnixMilli(),
		})
	})

	cdp.OnEvent("Page.javascriptDialogOpening", func(cdpSessionID string, raw json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab == nil {
			return
		}
		var ev struct {
			Type          string `json:"type"`
			Message       string `json:"message"`
			DefaultPrompt string `json:"defaultPrompt"`
		}
		if json.Unmarshal(raw, &ev) == nil {
			tab.mu.Lock()
			tab.dialog = &DialogInfo{Type: ev.Type, Message: ev.Message, DefaultPrompt: ev.DefaultPrompt}
			tab.mu.Unlock()
			m.emitSessionState(tab.OwnerSessionID)
		}
	})

	cdp.OnEvent("Page.javascriptDialogClosed", func(cdpSessionID string, _ json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab == nil {
			return
		}
		tab.mu.Lock()
		tab.dialog = nil
		tab.mu.Unlock()
		m.emitSessionState(tab.OwnerSessionID)
	})

	cdp.OnEvent("Page.frameStartedLoading", func(cdpSessionID string, _ json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab != nil {
			tab.markLoading()
		}
	})

	cdp.OnEvent("Page.frameStoppedLoading", func(cdpSessionID string, _ json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab != nil {
			tab.markLoadStopped()
		}
	})

	cdp.OnEvent("Page.loadEventFired", func(cdpSessionID string, _ json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		m.mu.Unlock()
		if tab != nil {
			tab.markLoadStopped()
		}
	})

	cdp.OnEvent("Page.frameNavigated", func(cdpSessionID string, raw json.RawMessage) {
		m.mu.Lock()
		tab := m.tabsByCDP[cdpSessionID]
		cfg := m.cfg
		m.mu.Unlock()
		if tab == nil {
			return
		}
		var ev struct {
			Frame struct {
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.Frame.ParentID == "" && ev.Frame.URL != "" {
			// Enforce domain/scheme security policy even after HTTP 302 redirects or clicked links.
			if err := ValidateNavigationURL(ev.Frame.URL, cfg); err != nil {
				tab.pushConsole(ConsoleEntry{
					Level:     "error",
					Text:      "navigation blocked by browser security policy: " + err.Error(),
					URL:       ev.Frame.URL,
					Timestamp: time.Now().UnixMilli(),
				})
				go func(ts *TabSession) {
					bCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					_ = ts.cdp.Call(bCtx, ts.CDPSessionID, "Page.navigate", map[string]any{"url": "about:blank"}, nil)
				}(tab)
				return
			}
			tab.markNavigated(ev.Frame.URL)
			go func(ts *TabSession) {
				hCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				ts.refreshNavigationHistory(hCtx)
				m.emitSessionState(ts.OwnerSessionID)
			}(tab)
		}
	})

	cdp.OnEvent("Browser.downloadWillBegin", func(_ string, raw json.RawMessage) {
		var ev struct {
			GUID              string `json:"guid"`
			URL               string `json:"url"`
			SuggestedFilename string `json:"suggestedFilename"`
		}
		if json.Unmarshal(raw, &ev) != nil || ev.GUID == "" {
			return
		}
		m.mu.Lock()
		dlPath := ""
		if m.downloadDir != "" && ev.SuggestedFilename != "" {
			dlPath = filepath.Join(m.downloadDir, filepath.Base(ev.SuggestedFilename))
		}
		if _, exists := m.downloads[ev.GUID]; !exists {
			m.downloadOrder = append(m.downloadOrder, ev.GUID)
			if len(m.downloadOrder) > 50 {
				oldest := m.downloadOrder[0]
				m.downloadOrder = m.downloadOrder[1:]
				delete(m.downloads, oldest)
			}
		}
		m.downloads[ev.GUID] = &DownloadEntry{
			GUID:              ev.GUID,
			URL:               ev.URL,
			SuggestedFilename: ev.SuggestedFilename,
			Path:              dlPath,
			State:             "inProgress",
			Timestamp:         time.Now().UnixMilli(),
		}
		m.mu.Unlock()
	})

	cdp.OnEvent("Browser.downloadProgress", func(_ string, raw json.RawMessage) {
		var ev struct {
			GUID          string  `json:"guid"`
			TotalBytes    float64 `json:"totalBytes"`
			ReceivedBytes float64 `json:"receivedBytes"`
			State         string  `json:"state"`
		}
		if json.Unmarshal(raw, &ev) != nil || ev.GUID == "" {
			return
		}
		m.mu.Lock()
		if entry := m.downloads[ev.GUID]; entry != nil {
			entry.TotalBytes = int64(ev.TotalBytes)
			entry.ReceivedBytes = int64(ev.ReceivedBytes)
			if ev.State != "" {
				entry.State = ev.State
			}
			entry.Timestamp = time.Now().UnixMilli()
		}
		m.mu.Unlock()
	})

	cdp.OnEvent("Target.targetCreated", func(_ string, raw json.RawMessage) {
		var ev struct {
			TargetInfo struct {
				TargetID         string `json:"targetId"`
				Type             string `json:"type"`
				URL              string `json:"url"`
				Title            string `json:"title"`
				OpenerID         string `json:"openerId"`
				BrowserContextID string `json:"browserContextId"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		ti := ev.TargetInfo
		if ti.Type != "page" || ti.TargetID == "" || ti.OpenerID == "" {
			return
		}
		m.mu.Lock()
		if m.tabsByTarget[ti.TargetID] != nil {
			m.mu.Unlock()
			return
		}
		opener := m.tabsByTarget[ti.OpenerID]
		m.mu.Unlock()
		if opener == nil {
			return
		}
		go m.attachDiscoveredPopup(cdp, opener.OwnerSessionID, ti.TargetID, ti.BrowserContextID, ti.URL, ti.Title)
	})

	cdp.OnEvent("Target.targetDestroyed", func(_ string, raw json.RawMessage) {
		var ev struct {
			TargetID string `json:"targetId"`
		}
		if json.Unmarshal(raw, &ev) != nil || ev.TargetID == "" {
			return
		}
		m.removeTabByTarget(ev.TargetID)
	})

	cdp.OnEvent("Target.detachedFromTarget", func(_ string, raw json.RawMessage) {
		var ev struct {
			SessionID string `json:"sessionId"`
			TargetID  string `json:"targetId"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		if ev.TargetID != "" {
			m.removeTabByTarget(ev.TargetID)
			return
		}
		if ev.SessionID != "" {
			m.mu.Lock()
			t := m.tabsByCDP[ev.SessionID]
			m.mu.Unlock()
			if t != nil {
				m.removeTabByTarget(t.TargetID)
			}
		}
	})
}

func (m *Manager) attachDiscoveredPopup(cdp *CDPClient, ownerSessionID, targetID, bctxID, initialURL, initialTitle string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var aRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := cdp.Call(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": targetID,
		"flatten":  true,
	}, &aRes); err != nil || aRes.SessionID == "" {
		return
	}

	tabID := "bt_" + uuid.NewString()[:28]
	tab := newTabSession(tabID, targetID, aRes.SessionID, bctxID, ownerSessionID, cdp)
	tab.mu.Lock()
	tab.url = initialURL
	tab.title = initialTitle
	tab.mu.Unlock()

	m.mu.Lock()
	if m.cdp != cdp || m.tabsByTarget[targetID] != nil {
		m.mu.Unlock()
		return
	}
	m.tabsBySession[ownerSessionID] = append(m.tabsBySession[ownerSessionID], tab)
	m.activeTabBySession[ownerSessionID] = tabID
	m.tabsByID[tabID] = tab
	m.tabsByCDP[aRes.SessionID] = tab
	m.tabsByTarget[targetID] = tab
	m.lastUsedAt = time.Now()
	m.mu.Unlock()

	_ = tab.initDomains(ctx)
	m.emitSessionState(ownerSessionID)
}

func (m *Manager) removeTabByTarget(targetID string) {
	m.mu.Lock()
	t := m.tabsByTarget[targetID]
	if t == nil {
		m.mu.Unlock()
		return
	}
	owner := t.OwnerSessionID
	tabID := t.TabID
	delete(m.tabsByTarget, targetID)
	delete(m.tabsByID, tabID)
	delete(m.tabsByCDP, t.CDPSessionID)

	oldList := m.tabsBySession[owner]
	nextList := make([]*TabSession, 0, len(oldList))
	for _, item := range oldList {
		if item.TabID != tabID {
			nextList = append(nextList, item)
		}
	}
	if len(nextList) > 0 {
		m.tabsBySession[owner] = nextList
	} else {
		delete(m.tabsBySession, owner)
	}
	if m.activeTabBySession[owner] == tabID {
		if len(nextList) > 0 {
			m.activeTabBySession[owner] = nextList[len(nextList)-1].TabID
		} else {
			delete(m.activeTabBySession, owner)
		}
	}
	m.mu.Unlock()

	t.setHumanControl(false)
	t.mu.Lock()
	t.streamActive = false
	t.mu.Unlock()
	m.emitSessionState(owner)
}

func (m *Manager) createTab(ctx context.Context, sessionID string) (*TabSession, error) {
	cdp, cfg, err := m.ensureBackend(ctx)
	if err != nil {
		return nil, err
	}

	var bctxID string
	if cfg.ProfileMode == ProfileEphemeral {
		m.mu.Lock()
		bctxID = m.browserCtxBySession[sessionID]
		m.mu.Unlock()
		if bctxID == "" {
			var bRes struct {
				BrowserContextID string `json:"browserContextId"`
			}
			if cErr := cdp.Call(ctx, "", "Target.createBrowserContext", map[string]any{"disposeOnDetach": true}, &bRes); cErr == nil && bRes.BrowserContextID != "" {
				bctxID = bRes.BrowserContextID
				m.mu.Lock()
				m.browserCtxBySession[sessionID] = bctxID
				m.mu.Unlock()
			}
		}
	}

	createParams := map[string]any{
		"url": "about:blank",
	}
	if bctxID != "" {
		createParams["browserContextId"] = bctxID
	}
	var tRes struct {
		TargetID string `json:"targetId"`
	}
	if err := cdp.Call(ctx, "", "Target.createTarget", createParams, &tRes); err != nil {
		return nil, err
	}

	var aRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := cdp.Call(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": tRes.TargetID,
		"flatten":  true,
	}, &aRes); err != nil {
		return nil, err
	}

	tabID := "bt_" + uuid.NewString()[:28]
	tab := newTabSession(tabID, tRes.TargetID, aRes.SessionID, bctxID, sessionID, cdp)

	m.mu.Lock()
	m.tabsBySession[sessionID] = append(m.tabsBySession[sessionID], tab)
	m.activeTabBySession[sessionID] = tabID
	m.tabsByID[tabID] = tab
	m.tabsByCDP[aRes.SessionID] = tab
	m.tabsByTarget[tRes.TargetID] = tab
	m.mu.Unlock()

	if err := tab.initDomains(ctx); err != nil {
		_ = m.closeTab(ctx, sessionID, tabID)
		return nil, err
	}
	m.emitSessionState(sessionID)
	return tab, nil
}

func (m *Manager) getOrCreateTab(ctx context.Context, sessionID, tabID string) (*TabSession, error) {
	m.mu.Lock()
	if tabID != "" {
		if t := m.tabsByID[tabID]; t != nil && t.OwnerSessionID == sessionID {
			m.lastUsedAt = time.Now()
			m.mu.Unlock()
			return t, nil
		}
		m.mu.Unlock()
		return nil, newError(ErrExecutionError, "none", fmt.Sprintf("tab %q not found in session", tabID))
	}
	if activeID := m.activeTabBySession[sessionID]; activeID != "" {
		if t := m.tabsByID[activeID]; t != nil {
			m.lastUsedAt = time.Now()
			m.mu.Unlock()
			return t, nil
		}
	}
	list := m.tabsBySession[sessionID]
	if len(list) > 0 {
		t := list[len(list)-1]
		m.activeTabBySession[sessionID] = t.TabID
		m.lastUsedAt = time.Now()
		m.mu.Unlock()
		return t, nil
	}
	m.mu.Unlock()

	return m.createTab(ctx, sessionID)
}

func (m *Manager) findReusableSameSiteTab(sessionID, targetURL string) *TabSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tabsBySession[sessionID] {
		t.mu.Lock()
		u := t.url
		t.mu.Unlock()
		if isSameSiteURL(u, targetURL) {
			return t
		}
	}
	return nil
}

func (m *Manager) openURL(ctx context.Context, sessionID, rawURL string, forceNewTab bool) (*TabSession, PageState, error) {
	_, cfg, err := m.ensureBackend(ctx)
	if err != nil {
		return nil, PageState{}, err
	}
	if err := ValidateNavigationURL(rawURL, cfg); err != nil {
		return nil, PageState{}, err
	}

	var tab *TabSession
	if !forceNewTab {
		tab = m.findReusableSameSiteTab(sessionID, rawURL)
	}
	if tab == nil {
		if forceNewTab {
			tab, err = m.createTab(ctx, sessionID)
		} else {
			tab, err = m.getOrCreateTab(ctx, sessionID, "")
		}
		if err != nil {
			return nil, PageState{}, err
		}
	}
	m.mu.Lock()
	m.activeTabBySession[sessionID] = tab.TabID
	m.mu.Unlock()

	state, err := tab.navigate(ctx, rawURL, cfg)
	m.emitSessionState(sessionID)
	return tab, state, err
}

func (m *Manager) configureDownloads(ctx context.Context, workDir string) {
	if strings.TrimSpace(workDir) == "" {
		return
	}
	dlDir := filepath.Join(workDir, ".nex-downloads")
	m.mu.Lock()
	cdp := m.cdp
	same := m.downloadDir == dlDir
	m.mu.Unlock()
	if cdp == nil || same {
		return
	}
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		return
	}
	dCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := cdp.Call(dCtx, "", "Browser.setDownloadBehavior", map[string]any{
		"behavior":      "allow",
		"downloadPath":  dlDir,
		"eventsEnabled": true,
	}, nil); err == nil {
		m.mu.Lock()
		m.downloadDir = dlDir
		m.mu.Unlock()
	}
}

func (m *Manager) listDownloads() []DownloadEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]DownloadEntry, 0, len(m.downloadOrder))
	for _, guid := range m.downloadOrder {
		if e := m.downloads[guid]; e != nil {
			out = append(out, *e)
		}
	}
	return out
}

func (m *Manager) listTabs(sessionID string) []TabInfo {
	m.mu.Lock()
	activeID := m.activeTabBySession[sessionID]
	list := append([]*TabSession(nil), m.tabsBySession[sessionID]...)
	m.mu.Unlock()

	out := make([]TabInfo, 0, len(list))
	for _, t := range list {
		out = append(out, t.Info(t.TabID == activeID))
	}
	return out
}

func (m *Manager) switchTab(ctx context.Context, sessionID, tabID string) (*TabSession, error) {
	m.mu.Lock()
	t := m.tabsByID[tabID]
	if t == nil || t.OwnerSessionID != sessionID {
		m.mu.Unlock()
		return nil, newError(ErrExecutionError, "none", fmt.Sprintf("tab %q not found", tabID))
	}
	m.activeTabBySession[sessionID] = tabID
	cdp := m.cdp
	m.mu.Unlock()

	if cdp != nil {
		_ = cdp.Call(ctx, "", "Target.activateTarget", map[string]any{"targetId": t.TargetID}, nil)
	}
	m.emitSessionState(sessionID)
	return t, nil
}

func (m *Manager) closeTab(ctx context.Context, sessionID, tabID string) error {
	m.mu.Lock()
	t := m.tabsByID[tabID]
	if t == nil || (sessionID != "" && t.OwnerSessionID != sessionID) {
		m.mu.Unlock()
		return newError(ErrExecutionError, "none", fmt.Sprintf("tab %q not found", tabID))
	}
	owner := t.OwnerSessionID
	delete(m.tabsByID, tabID)
	delete(m.tabsByCDP, t.CDPSessionID)
	delete(m.tabsByTarget, t.TargetID)

	oldList := m.tabsBySession[owner]
	nextList := make([]*TabSession, 0, len(oldList))
	for _, item := range oldList {
		if item.TabID != tabID {
			nextList = append(nextList, item)
		}
	}
	if len(nextList) > 0 {
		m.tabsBySession[owner] = nextList
	} else {
		delete(m.tabsBySession, owner)
	}
	if m.activeTabBySession[owner] == tabID {
		if len(nextList) > 0 {
			m.activeTabBySession[owner] = nextList[len(nextList)-1].TabID
		} else {
			delete(m.activeTabBySession, owner)
		}
	}
	cdp := m.cdp
	m.mu.Unlock()

	t.setHumanControl(false)
	_ = t.StopScreencast(ctx)
	if cdp != nil {
		_ = cdp.Call(ctx, "", "Target.closeTarget", map[string]any{"targetId": t.TargetID}, nil)
	}
	m.emitSessionState(owner)
	return nil
}

func (m *Manager) SessionState(sessionID string) SessionStatePayload {
	tabs := m.listTabs(sessionID)
	m.mu.Lock()
	activeID := m.activeTabBySession[sessionID]
	m.mu.Unlock()

	human := false
	for _, t := range tabs {
		if t.TabID == activeID && t.HumanControl {
			human = true
			break
		}
	}
	return SessionStatePayload{
		SessionID:    sessionID,
		RunnerID:     m.runnerID,
		Tabs:         tabs,
		ActiveTabID:  activeID,
		HumanControl: human,
		Handoff:      m.handoff.Current(sessionID),
	}
}

func (m *Manager) emitSessionState(sessionID string) {
	if m.onState == nil || sessionID == "" {
		return
	}
	m.onState(m.SessionState(sessionID))
}

func (m *Manager) Probe(ctx context.Context) ProbeResult {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	if cfg.Mode == ModeExtensionBridge {
		res := ProbeResult{
			Mode:        ModeExtensionBridge,
			BrowserName: "Nex Browser Bridge Extension",
		}
		br, err := m.ensureBridge()
		if err != nil {
			res.Status = "error"
			res.Error = err.Error()
			return res
		}
		res.ExecutablePath = "ws://" + br.Addr() + "/ws/bridge"
		if br.Connected() {
			res.Status = "ready"
			res.Version = "connected"
		} else {
			res.Status = "backend_unavailable"
			res.Error = "Waiting for Nex Browser Bridge Chrome extension to connect to " + res.ExecutablePath
		}
		return res
	}
	return Probe(ctx, m.dataDir, cfg)
}

func (m *Manager) Install(ctx context.Context, mirrorOverride string) (ProbeResult, error) {
	m.mu.Lock()
	mirror := strings.TrimSpace(mirrorOverride)
	if mirror == "" {
		mirror = m.cfg.DownloadMirror
	}
	cb := m.onInstallProgress
	m.mu.Unlock()
	return InstallHeadlessShell(ctx, m.dataDir, mirror, m.hc, cb)
}

func (m *Manager) ClearData(mode string) error {
	pdir := m.profileDir()
	if mode == "cache" {
		m.mu.Lock()
		tabs := make([]*TabSession, 0, len(m.tabsByID))
		for _, t := range m.tabsByID {
			tabs = append(tabs, t)
		}
		m.mu.Unlock()
		for _, t := range tabs {
			cCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = t.cdp.Call(cCtx, t.CDPSessionID, "Network.clearBrowserCache", nil, nil)
			cancel()
		}
		if pdir != "" {
			for _, sub := range []string{
				filepath.Join(pdir, "Default", "Cache"),
				filepath.Join(pdir, "Default", "Code Cache"),
				filepath.Join(pdir, "Default", "GPUCache"),
			} {
				_ = os.RemoveAll(sub)
			}
		}
		return nil
	}
	m.shutdownBackend()
	if pdir == "" {
		return nil
	}
	return os.RemoveAll(pdir)
}

func (m *Manager) HandleControl(ctx context.Context, req ControlRequest) (SessionStatePayload, error) {
	sid := strings.TrimSpace(req.SessionID)
	// Allow tab-scoped teardown actions (like stream_stop sent by server on client WS disconnect)
	// to resolve their owning session from tab_id when session_id is omitted.
	if sid == "" && req.TabID != "" && (req.Action == "stream_stop" || req.Action == "close_tab") {
		m.mu.Lock()
		t := m.tabsByID[req.TabID]
		if t != nil {
			sid = t.OwnerSessionID
		}
		m.mu.Unlock()
		if sid == "" && req.Action == "stream_stop" {
			return SessionStatePayload{}, nil
		}
	}
	if sid == "" {
		return SessionStatePayload{}, fmt.Errorf("session_id is required")
	}

	switch req.Action {
	case "get_state":
		return m.SessionState(sid), nil
	case "get_diagnostics":
		m.mu.Lock()
		var t *TabSession
		if req.TabID != "" {
			t = m.tabsByID[req.TabID]
		} else if activeID := m.activeTabBySession[sid]; activeID != "" {
			t = m.tabsByID[activeID]
		}
		m.mu.Unlock()
		st := m.SessionState(sid)
		if t != nil {
			st.Diagnostics = &SessionDiagnostics{
				TabID:   t.TabID,
				Console: t.consoleEntries(""),
				Network: t.networkEntries(false),
			}
		}
		return st, nil
	case "navigate":
		if _, _, err := m.openURL(ctx, sid, req.URL, false); err != nil {
			return SessionStatePayload{}, err
		}
	case "new_tab":
		t, err := m.createTab(ctx, sid)
		if err != nil {
			return SessionStatePayload{}, err
		}
		if req.URL != "" {
			if _, err := t.navigate(ctx, req.URL, m.Config()); err != nil {
				return SessionStatePayload{}, err
			}
		}
	case "switch_tab":
		if _, err := m.switchTab(ctx, sid, req.TabID); err != nil {
			return SessionStatePayload{}, err
		}
	case "close_tab":
		if err := m.closeTab(ctx, sid, req.TabID); err != nil {
			return SessionStatePayload{}, err
		}
	case "back":
		t, err := m.getOrCreateTab(ctx, sid, req.TabID)
		if err != nil {
			return SessionStatePayload{}, err
		}
		if _, err := t.back(ctx); err != nil {
			return SessionStatePayload{}, err
		}
	case "forward":
		t, err := m.getOrCreateTab(ctx, sid, req.TabID)
		if err != nil {
			return SessionStatePayload{}, err
		}
		if _, err := t.forward(ctx); err != nil {
			return SessionStatePayload{}, err
		}
	case "reload":
		t, err := m.getOrCreateTab(ctx, sid, req.TabID)
		if err != nil {
			return SessionStatePayload{}, err
		}
		if _, err := t.reload(ctx); err != nil {
			return SessionStatePayload{}, err
		}
	case "stop":
		m.mu.Lock()
		t := m.tabsByID[req.TabID]
		if t == nil {
			if activeID := m.activeTabBySession[sid]; activeID != "" {
				t = m.tabsByID[activeID]
			}
		}
		m.mu.Unlock()
		if t != nil {
			_ = t.stopLoading(ctx)
		}
	case "set_viewport":
		t, err := m.getOrCreateTab(ctx, sid, req.TabID)
		if err != nil {
			return SessionStatePayload{}, err
		}
		if err := t.setViewportWithScale(ctx, req.Width, req.Height, req.DeviceScale); err != nil {
			return SessionStatePayload{}, err
		}
	case "stream_start":
		t, err := m.getOrCreateTab(ctx, sid, req.TabID)
		if err != nil {
			return SessionStatePayload{}, err
		}
		if err := t.StartScreencast(ctx, req.Quality, req.MaxWidth, req.MaxHeight); err != nil {
			return SessionStatePayload{}, err
		}
	case "stream_stop":
		m.mu.Lock()
		t := m.tabsByID[req.TabID]
		m.mu.Unlock()
		if t != nil {
			_ = t.StopScreencast(ctx)
		}
	case "takeover":
		t, err := m.getOrCreateTab(ctx, sid, req.TabID)
		if err != nil {
			return SessionStatePayload{}, err
		}
		t.setHumanControl(true)
	case "handback":
		t, err := m.getOrCreateTab(ctx, sid, req.TabID)
		if err != nil {
			return SessionStatePayload{}, err
		}
		t.setHumanControl(false)
		m.handoff.Resolve(sid, true)
	default:
		return SessionStatePayload{}, fmt.Errorf("unknown browser control action %q", req.Action)
	}

	st := m.SessionState(sid)
	m.emitSessionState(sid)
	return st, nil
}

func (m *Manager) HandleInput(ctx context.Context, ev InputEvent) error {
	m.mu.Lock()
	var t *TabSession
	if ev.TabID != "" {
		t = m.tabsByID[ev.TabID]
	} else if activeID := m.activeTabBySession[ev.SessionID]; activeID != "" {
		t = m.tabsByID[activeID]
	}
	m.mu.Unlock()
	if t == nil {
		return nil
	}
	return t.DispatchInput(ctx, ev)
}

func (m *Manager) HandleHandoffResolution(sessionID string, resumed bool) bool {
	return m.handoff.Resolve(sessionID, resumed)
}
