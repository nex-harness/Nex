//go:build !ios && !android

package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const (
	maxHostDebugLogs = 500
	debugInfoFile    = "debug.json"
)

// DebugBridgeInfo is written to $DATA_DIR/debug.json (0600) while Desktop Debug Mode is active.
type DebugBridgeInfo struct {
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	URL       string `json:"url"`
	Token     string `json:"token"`
	InfoFile  string `json:"info_file"`
	StartedAt int64  `json:"started_at"`
}

// DebugLogEntry represents one captured log line from the Go host, main WebView, or a plugin iframe.
type DebugLogEntry struct {
	Seq      int64  `json:"seq"`
	TS       int64  `json:"ts"`
	Source   string `json:"source"` // "host" | "main" | "iframe"
	Level    string `json:"level"`  // "info" | "log" | "warn" | "error" | "network"
	Message  string `json:"message"`
	FrameURL string `json:"frame_url,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

type debugPageDriver interface {
	EvalContext(ctx context.Context, code string) (any, error)
	URL() string
	Reload(ignoreCache bool)
	OpenDevTools()
	CloseDevTools()
	ToggleDevTools()
	IsDevToolsOpened() bool
}

type mygoPageDriver struct {
	page *mygo.Page
}

func (d *mygoPageDriver) EvalContext(ctx context.Context, code string) (any, error) {
	if d == nil || d.page == nil {
		return nil, errors.New("desktop window page is not available")
	}
	return d.page.EvalContext(ctx, code)
}

func (d *mygoPageDriver) URL() string {
	if d == nil || d.page == nil {
		return ""
	}
	return d.page.URL()
}

func (d *mygoPageDriver) Reload(ignoreCache bool) {
	if d == nil || d.page == nil {
		return
	}
	if ignoreCache {
		d.page.ReloadIgnoringCache()
		return
	}
	d.page.Reload()
}

func (d *mygoPageDriver) OpenDevTools() {
	if d != nil && d.page != nil {
		d.page.OpenDevTools()
	}
}

func (d *mygoPageDriver) CloseDevTools() {
	if d != nil && d.page != nil {
		d.page.CloseDevTools()
	}
}

func (d *mygoPageDriver) ToggleDevTools() {
	if d != nil && d.page != nil {
		d.page.ToggleDevTools()
	}
}

func (d *mygoPageDriver) IsDevToolsOpened() bool {
	if d == nil || d.page == nil {
		return false
	}
	return d.page.IsDevToolsOpened()
}

// hostLogRing captures recent Go standard log lines for /debug/logs without unbounded growth.
type hostLogRing struct {
	mu      sync.Mutex
	nextSeq int64
	entries []DebugLogEntry
	max     int
}

func newHostLogRing(maxEntries int) *hostLogRing {
	if maxEntries <= 0 {
		maxEntries = maxHostDebugLogs
	}
	return &hostLogRing{max: maxEntries}
}

func (r *hostLogRing) Write(p []byte) (int, error) {
	line := strings.TrimSpace(string(p))
	if line != "" {
		r.Append("info", line)
	}
	return len(p), nil
}

func (r *hostLogRing) Append(level, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextSeq++
	r.entries = append(r.entries, DebugLogEntry{
		Seq:     r.nextSeq,
		TS:      time.Now().UnixMilli(),
		Source:  "host",
		Level:   level,
		Message: msg,
	})
	if len(r.entries) > r.max {
		r.entries = r.entries[len(r.entries)-r.max:]
	}
}

func (r *hostLogRing) ListSince(since int64, limit int) []DebugLogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]DebugLogEntry, 0, len(r.entries))
	for _, e := range r.entries {
		if e.Seq > since {
			out = append(out, e)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func (r *hostLogRing) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

// DesktopDebugBridge runs an opt-in, loopback-only, Bearer-token-authenticated HTTP debug API
// backed by mygo's Page.EvalContext and PreloadAllFrames so local tools or agents can inspect
// WebView + plugin iframe logs and drive clicks/inputs without hijacking OS input focus.
type DesktopDebugBridge struct {
	mu         sync.Mutex
	dataDir    string
	hostSvc    *HostService
	getPage    func() debugPageDriver
	hostLogs   *hostLogRing
	origLogOut io.Writer
	logHooked  bool
	srv        *http.Server
	ln         net.Listener
	token      string
	frameNonce string
	info       *DebugBridgeInfo
}

func NewDesktopDebugBridge(dataDir string, hostSvc *HostService, getPage func() debugPageDriver) *DesktopDebugBridge {
	return &DesktopDebugBridge{
		dataDir:  strings.TrimSpace(dataDir),
		hostSvc:  hostSvc,
		getPage:  getPage,
		hostLogs: newHostLogRing(maxHostDebugLogs),
	}
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func validateLoopbackAddr(addr string) (string, error) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return "127.0.0.1:0", nil
	}
	host, port, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid debug listen address %q: %w", addr, err)
	}
	lh := strings.ToLower(strings.TrimSpace(host))
	if lh != "127.0.0.1" && lh != "::1" && lh != "localhost" {
		return "", fmt.Errorf("debug bridge must bind strictly to loopback (got %q)", host)
	}
	if port == "" {
		port = "0"
	}
	return net.JoinHostPort(host, port), nil
}

// Start binds the loopback debug server, persists $DATA_DIR/debug.json (0600), and begins serving.
func (b *DesktopDebugBridge) Start(listenAddr string) (*DebugBridgeInfo, error) {
	normAddr, err := validateLoopbackAddr(listenAddr)
	if err != nil {
		return nil, err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.info != nil {
		cp := *b.info
		return &cp, nil
	}

	token, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	nonce, err := randomHex(16)
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", normAddr)
	if err != nil {
		return nil, err
	}

	infoFile := ""
	if b.dataDir != "" {
		_ = os.MkdirAll(b.dataDir, 0o700)
		infoFile = filepath.Join(b.dataDir, debugInfoFile)
	}
	info := &DebugBridgeInfo{
		PID:       os.Getpid(),
		Addr:      ln.Addr().String(),
		URL:       "http://" + ln.Addr().String(),
		Token:     token,
		InfoFile:  infoFile,
		StartedAt: time.Now().UnixMilli(),
	}
	if infoFile != "" {
		raw, _ := json.MarshalIndent(info, "", "  ")
		if wErr := os.WriteFile(infoFile, raw, 0o600); wErr != nil {
			_ = ln.Close()
			return nil, fmt.Errorf("write debug.json: %w", wErr)
		}
	}

	if !b.logHooked {
		b.origLogOut = log.Writer()
		log.SetOutput(io.MultiWriter(b.origLogOut, b.hostLogs))
		b.logHooked = true
	}

	b.token = token
	b.frameNonce = nonce
	b.ln = ln
	b.info = info

	srv := &http.Server{
		Handler:           b.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	b.srv = srv
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			b.hostLogs.Append("error", "desktop debug bridge stopped: "+err.Error())
		}
	}()
	b.hostLogs.Append("info", "desktop debug bridge listening on "+info.URL)

	cp := *info
	return &cp, nil
}

// Stop shuts down the loopback debug server and removes $DATA_DIR/debug.json.
func (b *DesktopDebugBridge) Stop() {
	b.mu.Lock()
	srv := b.srv
	info := b.info
	origOut := b.origLogOut
	hooked := b.logHooked
	b.srv = nil
	b.ln = nil
	b.info = nil
	b.token = ""
	b.logHooked = false
	b.mu.Unlock()

	if hooked && origOut != nil {
		log.SetOutput(origOut)
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
		cancel()
	}
	if info != nil && info.InfoFile != "" {
		_ = os.Remove(info.InfoFile)
	}
}

// Info returns the active debug bridge descriptor, or nil if stopped.
func (b *DesktopDebugBridge) Info() *DebugBridgeInfo {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.info == nil {
		return nil
	}
	cp := *b.info
	return &cp
}

// IsRunning reports whether the loopback debug bridge is currently listening.
func (b *DesktopDebugBridge) IsRunning() bool {
	return b.Info() != nil
}

// PreloadScript builds the self-contained preload script injected into the main window and all
// plugin iframes (via PageOptions.PreloadAllFrames) while Debug Mode is enabled.
func (b *DesktopDebugBridge) PreloadScript() string {
	b.mu.Lock()
	nonce := b.frameNonce
	b.mu.Unlock()
	if nonce == "" {
		return ""
	}
	return buildDebugPreloadScript(nonce)
}

func (b *DesktopDebugBridge) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/info", b.handleInfo)
	mux.HandleFunc("/debug/logs", b.handleLogs)
	mux.HandleFunc("/debug/eval", b.handleEval)
	mux.HandleFunc("/debug/snapshot", b.handleSnapshot)
	mux.HandleFunc("/debug/click", b.handleClick)
	mux.HandleFunc("/debug/fill", b.handleFill)
	mux.HandleFunc("/debug/reload", b.handleReload)
	mux.HandleFunc("/debug/devtools", b.handleDevTools)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Reject any browser cross-origin requests unconditionally.
		if strings.TrimSpace(r.Header.Get("Origin")) != "" {
			writeDebugJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "cross-origin debug requests are forbidden"})
			return
		}
		b.mu.Lock()
		expected := b.token
		b.mu.Unlock()
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			writeDebugJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "missing bearer token"})
			return
		}
		got := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
		if expected == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
			writeDebugJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid bearer token"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func writeDebugJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (b *DesktopDebugBridge) page() debugPageDriver {
	if b.getPage == nil {
		return nil
	}
	return b.getPage()
}

func (b *DesktopDebugBridge) handleInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	info := b.Info()
	out := map[string]any{
		"ok":             true,
		"pid":            os.Getpid(),
		"platform":       runtime.GOOS,
		"arch":           runtime.GOARCH,
		"host_log_count": b.hostLogs.Count(),
	}
	if info != nil {
		out["debug_addr"] = info.Addr
		out["debug_url"] = info.URL
		out["info_file"] = info.InfoFile
		out["started_at"] = info.StartedAt
	}
	if b.hostSvc != nil {
		hInfo := b.hostSvc.Info()
		out["version"] = hInfo.Version
		out["connection_mode"] = hInfo.ConnectionMode
		out["server_url"] = hInfo.ServerURL
		out["local_url"] = hInfo.LocalURL
		out["active_host_name"] = hInfo.ActiveHostName
		out["active_transport"] = hInfo.ActiveTransport
	}
	if p := b.page(); p != nil {
		out["page_url"] = p.URL()
		out["devtools_open"] = p.IsDevToolsOpened()
	}
	writeDebugJSON(w, http.StatusOK, out)
}

func (b *DesktopDebugBridge) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	source := strings.ToLower(strings.TrimSpace(q.Get("source")))
	if source == "" {
		source = "all"
	}

	hostEntries := make([]DebugLogEntry, 0)
	if source == "all" || source == "host" {
		hostEntries = b.hostLogs.ListSince(since, limit)
	}

	webEntries := make([]DebugLogEntry, 0)
	if source == "all" || source == "main" || source == "iframe" || source == "web" {
		if p := b.page(); p != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			js := fmt.Sprintf(`window.__nexDebug ? window.__nexDebug.getLogs(%d, %q, %d) : []`, since, source, limit)
			raw, err := p.EvalContext(ctx, js)
			cancel()
			if err == nil && raw != nil {
				if jb, mErr := json.Marshal(raw); mErr == nil {
					_ = json.Unmarshal(jb, &webEntries)
				}
			}
		}
	}

	writeDebugJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"host_logs": hostEntries,
		"web_logs":  webEntries,
	})
}

func (b *DesktopDebugBridge) evalInTarget(ctx context.Context, frame, cmd string, payload any, timeoutMS int) (any, error) {
	p := b.page()
	if p == nil {
		return nil, errors.New("desktop window is not open")
	}
	if timeoutMS <= 0 {
		timeoutMS = 10_000
	}
	if timeoutMS > 60_000 {
		timeoutMS = 60_000
	}
	evalCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	trimmedFrame := strings.TrimSpace(frame)
	if trimmedFrame != "" {
		js := fmt.Sprintf(`(async () => {
			if (!window.__nexDebug) throw new Error("debug preload script not active; toggle Debug Mode or reload window");
			return await window.__nexDebug.invokeFrame(%q, %q, %s, %d);
		})()`, trimmedFrame, cmd, string(payloadJSON), timeoutMS)
		return p.EvalContext(evalCtx, js)
	}

	switch cmd {
	case "eval":
		codeMap, _ := payload.(map[string]any)
		code, _ := codeMap["code"].(string)
		return p.EvalContext(evalCtx, code)
	case "snapshot":
		js := fmt.Sprintf(`window.__nexDebug ? window.__nexDebug.snapshot(%s) : (function(){ throw new Error("debug preload script not active"); })()`, string(payloadJSON))
		return p.EvalContext(evalCtx, js)
	case "click":
		js := fmt.Sprintf(`window.__nexDebug ? window.__nexDebug.click(%s) : (function(){ throw new Error("debug preload script not active"); })()`, string(payloadJSON))
		return p.EvalContext(evalCtx, js)
	case "fill":
		js := fmt.Sprintf(`window.__nexDebug ? window.__nexDebug.fill(%s) : (function(){ throw new Error("debug preload script not active"); })()`, string(payloadJSON))
		return p.EvalContext(evalCtx, js)
	default:
		return nil, fmt.Errorf("unsupported debug command %q", cmd)
	}
}

func (b *DesktopDebugBridge) handleEval(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Code      string `json:"code"`
		Frame     string `json:"frame"`
		TimeoutMS int    `json:"timeout_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDebugJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		writeDebugJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "code is required"})
		return
	}
	res, err := b.evalInTarget(r.Context(), req.Frame, "eval", map[string]any{"code": req.Code}, req.TimeoutMS)
	if err != nil {
		writeDebugJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeDebugJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (b *DesktopDebugBridge) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	maxEls, _ := strconv.Atoi(q.Get("max"))
	if maxEls <= 0 || maxEls > 500 {
		maxEls = 120
	}
	res, err := b.evalInTarget(r.Context(), q.Get("frame"), "snapshot", map[string]any{"max": maxEls}, 10_000)
	if err != nil {
		writeDebugJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeDebugJSON(w, http.StatusOK, map[string]any{"ok": true, "snapshot": res})
}

func (b *DesktopDebugBridge) handleClick(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Selector string `json:"selector"`
		TestID   string `json:"testid"`
		Text     string `json:"text"`
		Frame    string `json:"frame"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDebugJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	res, err := b.evalInTarget(r.Context(), req.Frame, "click", map[string]any{
		"selector": req.Selector,
		"testid":   req.TestID,
		"text":     req.Text,
	}, 10_000)
	if err != nil {
		writeDebugJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeDebugJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (b *DesktopDebugBridge) handleFill(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Selector string `json:"selector"`
		TestID   string `json:"testid"`
		Text     string `json:"text"`
		Value    string `json:"value"`
		Frame    string `json:"frame"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDebugJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	res, err := b.evalInTarget(r.Context(), req.Frame, "fill", map[string]any{
		"selector": req.Selector,
		"testid":   req.TestID,
		"text":     req.Text,
		"value":    req.Value,
	}, 10_000)
	if err != nil {
		writeDebugJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeDebugJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (b *DesktopDebugBridge) handleReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p := b.page()
	if p == nil {
		writeDebugJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "desktop window is not open"})
		return
	}
	var req struct {
		IgnoreCache *bool `json:"ignore_cache"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	ignoreCache := true
	if req.IgnoreCache != nil {
		ignoreCache = *req.IgnoreCache
	}
	p.Reload(ignoreCache)
	writeDebugJSON(w, http.StatusOK, map[string]any{"ok": true, "ignore_cache": ignoreCache})
}

func (b *DesktopDebugBridge) handleDevTools(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p := b.page()
	if p == nil {
		writeDebugJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "desktop window is not open"})
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "open":
		p.OpenDevTools()
	case "close":
		p.CloseDevTools()
	default:
		p.ToggleDevTools()
	}
	writeDebugJSON(w, http.StatusOK, map[string]any{"ok": true, "devtools_open": p.IsDevToolsOpened()})
}

func buildDebugPreloadScript(nonce string) string {
	return fmt.Sprintf(`(function () {
  if (window.__nexDebugInstalled) return;
  window.__nexDebugInstalled = true;
  var NONCE = %q;
  var IS_TOP = (window === window.top);
  var MAX_LOGS = 400;
  var logs = [];
  var seq = 0;

  function fmtArg(v) {
    if (v === null) return 'null';
    if (v === undefined) return 'undefined';
    if (typeof v === 'string') return v;
    if (v instanceof Error) return v.stack || v.message || String(v);
    try { return JSON.stringify(v); } catch (_) { return String(v); }
  }

  function pushLog(source, level, message, frameUrl, detail) {
    var entry = {
      seq: ++seq,
      ts: Date.now(),
      source: source,
      level: level,
      message: String(message || '').slice(0, 2000),
      frame_url: frameUrl || location.href,
      detail: detail ? String(detail).slice(0, 2000) : ''
    };
    if (IS_TOP) {
      logs.push(entry);
      if (logs.length > MAX_LOGS) logs = logs.slice(-MAX_LOGS);
    } else {
      try {
        window.top.postMessage({ __nexDebugNonce: NONCE, type: 'nex.debug.log', entry: entry }, '*');
      } catch (_) {}
    }
  }

  ['log', 'info', 'warn', 'error'].forEach(function (lvl) {
    var orig = console[lvl];
    if (typeof orig !== 'function') return;
    console[lvl] = function () {
      try {
        var parts = [];
        for (var i = 0; i < arguments.length; i++) parts.push(fmtArg(arguments[i]));
        pushLog(IS_TOP ? 'main' : 'iframe', lvl, parts.join(' '), location.href, '');
      } catch (_) {}
      return orig.apply(console, arguments);
    };
  });

  window.addEventListener('error', function (ev) {
    pushLog(IS_TOP ? 'main' : 'iframe', 'error', ev.message || 'Uncaught error', location.href, (ev.filename || '') + ':' + (ev.lineno || 0));
  });

  window.addEventListener('unhandledrejection', function (ev) {
    pushLog(IS_TOP ? 'main' : 'iframe', 'error', 'UnhandledRejection: ' + fmtArg(ev.reason), location.href, '');
  });

  if (typeof window.fetch === 'function') {
    var origFetch = window.fetch.bind(window);
    window.fetch = function (input, init) {
      var url = typeof input === 'string' ? input : (input && input.url) || '';
      var method = (init && init.method) || (input && input.method) || 'GET';
      return origFetch(input, init).then(function (resp) {
        if (!resp.ok) {
          try {
            resp.clone().text().then(function (body) {
              pushLog(IS_TOP ? 'main' : 'iframe', 'network', method + ' ' + url + ' -> HTTP ' + resp.status, location.href, body.slice(0, 1500));
            }).catch(function () {});
          } catch (_) {}
        }
        return resp;
      }, function (err) {
        pushLog(IS_TOP ? 'main' : 'iframe', 'network', method + ' ' + url + ' -> FAILED', location.href, fmtArg(err));
        throw err;
      });
    };
  }

  function isVisible(el) {
    if (!el || !el.getBoundingClientRect) return false;
    var r = el.getBoundingClientRect();
    if (r.width === 0 && r.height === 0) return false;
    var cs = window.getComputedStyle ? getComputedStyle(el) : null;
    return !cs || (cs.display !== 'none' && cs.visibility !== 'hidden');
  }

  function describeSelector(el) {
    if (el.getAttribute && el.getAttribute('data-testid')) return '[data-testid="' + el.getAttribute('data-testid') + '"]';
    if (el.id) return '#' + el.id;
    var tag = (el.tagName || '').toLowerCase();
    var cls = typeof el.className === 'string' ? el.className.trim().split(/\s+/).slice(0, 2).join('.') : '';
    return cls ? tag + '.' + cls : tag;
  }

  function findTarget(target) {
    target = target || {};
    if (target.testid) {
      var byTestId = document.querySelector('[data-testid="' + String(target.testid).replace(/"/g, '\\"') + '"]');
      if (byTestId) return byTestId;
    }
    if (target.selector) {
      var bySel = document.querySelector(target.selector);
      if (bySel) return bySel;
    }
    if (target.text) {
      var want = String(target.text).trim().toLowerCase();
      var candidates = document.querySelectorAll('button, a, [role="button"], [role="tab"], [role="menuitem"], input, textarea, select, [data-session], .inbox-item, li, div');
      var partial = null;
      for (var i = 0; i < candidates.length; i++) {
        var el = candidates[i];
        if (!isVisible(el)) continue;
        var txt = (el.innerText || el.textContent || '').trim().toLowerCase();
        if (!txt) continue;
        if (txt === want) return el;
        if (!partial && txt.indexOf(want) !== -1 && el.children.length <= 4) partial = el;
      }
      if (partial) return partial;
    }
    return null;
  }

  function takeSnapshot(opts) {
    var maxEls = (opts && opts.max) || 120;
    var nodes = document.querySelectorAll('button, a, input, textarea, select, [role="button"], [role="tab"], [data-testid], [data-session], .inbox-item');
    var elements = [];
    for (var i = 0; i < nodes.length && elements.length < maxEls; i++) {
      var el = nodes[i];
      if (!isVisible(el)) continue;
      elements.push({
        index: elements.length,
        tag: (el.tagName || '').toLowerCase(),
        id: el.id || '',
        testid: (el.getAttribute && el.getAttribute('data-testid')) || '',
        role: (el.getAttribute && el.getAttribute('role')) || '',
        text: (el.innerText || el.textContent || '').trim().slice(0, 120),
        value: ('value' in el && el.value != null) ? String(el.value).slice(0, 120) : '',
        disabled: Boolean(el.disabled),
        selector: describeSelector(el)
      });
    }
    var iframes = [];
    var frameEls = document.querySelectorAll('iframe');
    for (var j = 0; j < frameEls.length; j++) {
      var fr = frameEls[j];
      iframes.push({
        index: j,
        plugin_id: (fr.getAttribute && fr.getAttribute('data-plugin-id')) || '',
        testid: (fr.getAttribute && fr.getAttribute('data-testid')) || '',
        title: fr.title || '',
        src: fr.src || ''
      });
    }
    return {
      url: location.href,
      title: document.title || '',
      text_excerpt: ((document.body && document.body.innerText) || '').trim().slice(0, 2000),
      iframes: iframes,
      elements: elements
    };
  }

  function doClick(target) {
    var el = findTarget(target);
    if (!el) throw new Error('element not found: ' + JSON.stringify(target));
    if (el.scrollIntoView) el.scrollIntoView({ block: 'center', inline: 'center' });
    el.click();
    return { clicked: true, tag: (el.tagName || '').toLowerCase(), selector: describeSelector(el), text: (el.innerText || el.textContent || '').trim().slice(0, 120) };
  }

  function doFill(target) {
    var el = findTarget(target);
    if (!el) throw new Error('element not found: ' + JSON.stringify(target));
    var val = String((target && target.value) || '');
    el.focus();
    var proto = el.tagName === 'TEXTAREA' ? window.HTMLTextAreaElement && HTMLTextAreaElement.prototype : window.HTMLInputElement && HTMLInputElement.prototype;
    var setter = proto && Object.getOwnPropertyDescriptor(proto, 'value');
    if (setter && setter.set) setter.set.call(el, val);
    else el.value = val;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return { filled: true, tag: (el.tagName || '').toLowerCase(), selector: describeSelector(el), value: val };
  }

  function execLocal(cmd, payload) {
    if (cmd === 'snapshot') return takeSnapshot(payload);
    if (cmd === 'click') return doClick(payload);
    if (cmd === 'fill') return doFill(payload);
    if (cmd === 'eval') return (0, eval)(String((payload && payload.code) || ''));
    throw new Error('unknown debug cmd: ' + cmd);
  }

  if (IS_TOP) {
    var pendingFrame = {};
    var reqSeq = 0;

    window.addEventListener('message', function (ev) {
      var d = ev.data;
      if (!d || typeof d !== 'object' || d.__nexDebugNonce !== NONCE) return;
      if (d.type === 'nex.debug.log' && d.entry) {
        var entry = d.entry;
        entry.seq = ++seq;
        entry.source = 'iframe';
        logs.push(entry);
        if (logs.length > MAX_LOGS) logs = logs.slice(-MAX_LOGS);
        return;
      }
      if (d.type === 'nex.debug.res' && d.reqId && pendingFrame[d.reqId]) {
        var h = pendingFrame[d.reqId];
        delete pendingFrame[d.reqId];
        clearTimeout(h.timer);
        if (d.ok) h.resolve(d.data);
        else h.reject(new Error(d.error || 'iframe debug command failed'));
      }
    });

    function findFrame(frameSpec) {
      var spec = String(frameSpec || '').trim();
      var frames = document.querySelectorAll('iframe');
      if (spec === 'active') {
        var activeFr = document.querySelector('iframe[data-testid="plugin-host-frame"]');
        if (activeFr) return activeFr;
      }
      if (spec.indexOf('plugin:') === 0) {
        var pid = spec.slice('plugin:'.length);
        for (var i = 0; i < frames.length; i++) {
          if (frames[i].getAttribute('data-plugin-id') === pid || (frames[i].src && frames[i].src.indexOf('/app-plugins/' + pid + '/') !== -1)) {
            return frames[i];
          }
        }
      }
      for (var j = 0; j < frames.length; j++) {
        if ((frames[j].src && frames[j].src.indexOf(spec) !== -1) || frames[j].title === spec || frames[j].getAttribute('data-plugin-id') === spec || frames[j].getAttribute('data-testid') === spec) {
          return frames[j];
        }
      }
      return null;
    }

    window.__nexDebug = {
      getLogs: function (since, source, limit) {
        var out = [];
        for (var i = 0; i < logs.length; i++) {
          var e = logs[i];
          if (e.seq <= (since || 0)) continue;
          if (source && source !== 'all' && source !== 'web' && e.source !== source) continue;
          out.push(e);
        }
        if (limit > 0 && out.length > limit) out = out.slice(-limit);
        return out;
      },
      snapshot: takeSnapshot,
      click: doClick,
      fill: doFill,
      invokeFrame: function (frameSpec, cmd, payload, timeoutMs) {
        var fr = findFrame(frameSpec);
        if (!fr || !fr.contentWindow) {
          return Promise.reject(new Error('iframe not found for "' + frameSpec + '"'));
        }
        return new Promise(function (resolve, reject) {
          var reqId = 'dbg_' + (++reqSeq);
          var timer = setTimeout(function () {
            delete pendingFrame[reqId];
            reject(new Error('iframe debug timeout for "' + frameSpec + '"'));
          }, timeoutMs || 10000);
          pendingFrame[reqId] = { resolve: resolve, reject: reject, timer: timer };
          fr.contentWindow.postMessage({ __nexDebugNonce: NONCE, type: 'nex.debug.cmd', reqId: reqId, cmd: cmd, payload: payload || {} }, '*');
        });
      }
    };
  } else {
    window.addEventListener('message', function (ev) {
      var d = ev.data;
      if (!d || typeof d !== 'object' || d.__nexDebugNonce !== NONCE || d.type !== 'nex.debug.cmd') return;
      Promise.resolve().then(function () {
        return execLocal(d.cmd, d.payload);
      }).then(function (data) {
        var safeData = data;
        if (safeData !== undefined) {
          try { safeData = JSON.parse(JSON.stringify(safeData)); } catch (_) { safeData = fmtArg(safeData); }
        }
        ev.source.postMessage({ __nexDebugNonce: NONCE, type: 'nex.debug.res', reqId: d.reqId, ok: true, data: safeData }, '*');
      }, function (err) {
        ev.source.postMessage({ __nexDebugNonce: NONCE, type: 'nex.debug.res', reqId: d.reqId, ok: false, error: fmtArg(err) }, '*');
      });
    });
  }
})();`, nonce)
}
