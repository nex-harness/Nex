package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// TargetSpec identifies a page element via snapshot ref, CSS selector, ARIA role+name,
// visible text, or viewport coordinates.
type TargetSpec struct {
	Ref      string   `json:"ref,omitempty"`
	Selector string   `json:"selector,omitempty"`
	Role     string   `json:"role,omitempty"`
	Name     string   `json:"name,omitempty"`
	Text     string   `json:"text,omitempty"`
	X        *float64 `json:"x,omitempty"`
	Y        *float64 `json:"y,omitempty"`
}

func (ts TargetSpec) hasLocator() bool {
	return ts.Ref != "" ||
		strings.TrimSpace(ts.Selector) != "" ||
		strings.TrimSpace(ts.Role) != "" ||
		strings.TrimSpace(ts.Text) != "" ||
		(ts.X != nil && ts.Y != nil)
}

const maxPendingNetworkReqs = 500

type pendingNetworkReq struct {
	URL    string
	Method string
	Type   string
}

// TabSession binds a single Chromium page target + flattened CDP session to an Agent session.
type TabSession struct {
	TabID            string
	TargetID         string
	CDPSessionID     string
	BrowserContextID string
	OwnerSessionID   string

	cdp *CDPClient

	mu           sync.Mutex
	url           string
	title         string
	viewport      Viewport
	deviceScale   float64
	canGoBack     bool
	canGoForward  bool
	navSeq        uint64
	loading       bool
	humanControl  bool
	humanResumeCh chan struct{}
	streamActive  bool
	inFlightAck   bool
	console       []ConsoleEntry
	network       []NetworkEntry
	pendingReqs   map[string]pendingNetworkReq
	dialog        *DialogInfo
	lastActiveAt  time.Time
}

func newTabSession(tabID, targetID, cdpSessID, bctxID, ownerSessID string, cdp *CDPClient) *TabSession {
	return &TabSession{
		TabID:            tabID,
		TargetID:         targetID,
		CDPSessionID:     cdpSessID,
		BrowserContextID: bctxID,
		OwnerSessionID:   ownerSessID,
		cdp:              cdp,
		viewport:         Viewport{Width: DefaultViewportWidth, Height: DefaultViewportHeight},
		deviceScale:      1,
		pendingReqs:      make(map[string]pendingNetworkReq),
		lastActiveAt:     time.Now(),
	}
}

func (t *TabSession) setHumanControl(active bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if active {
		if !t.humanControl {
			t.humanControl = true
			t.humanResumeCh = make(chan struct{})
		}
		return
	}
	if t.humanControl {
		t.humanControl = false
		if t.humanResumeCh != nil {
			close(t.humanResumeCh)
			t.humanResumeCh = nil
		}
	}
}

// waitForHumanControlRelease blocks an Agent action while a human user has manually
// taken over this tab, resuming immediately once the user hands control back (or cancels).
func (t *TabSession) waitForHumanControlRelease(ctx context.Context) error {
	for {
		t.mu.Lock()
		if !t.humanControl {
			t.mu.Unlock()
			return nil
		}
		ch := t.humanResumeCh
		t.mu.Unlock()
		if ch == nil {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func copyDialog(d *DialogInfo) *DialogInfo {
	if d == nil {
		return nil
	}
	cp := *d
	return &cp
}

func (t *TabSession) checkDialogBlocked() error {
	t.mu.Lock()
	d := copyDialog(t.dialog)
	t.mu.Unlock()
	if d == nil {
		return nil
	}
	return newError(ErrExecutionError, "none",
		fmt.Sprintf("tab is blocked by a JavaScript %s dialog (%q); call browser(action=\"handle_dialog\", accept=true|false) first", d.Type, d.Message))
}

func (t *TabSession) touch() {
	t.mu.Lock()
	t.lastActiveAt = time.Now()
	t.mu.Unlock()
}

func (t *TabSession) Info(active bool) TabInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	consoleErrs := 0
	for _, c := range t.console {
		if strings.EqualFold(c.Level, "error") {
			consoleErrs++
		}
	}
	netErrs := 0
	for _, n := range t.network {
		if n.Status >= 400 || n.ErrorText != "" {
			netErrs++
		}
	}
	dpr := t.deviceScale
	if dpr <= 0 {
		dpr = 1
	}
	return TabInfo{
		TabID:         t.TabID,
		URL:           t.url,
		Title:         t.title,
		Viewport:      t.viewport,
		DeviceScale:   dpr,
		Active:        active,
		Loading:       t.loading,
		CanGoBack:     t.canGoBack,
		CanGoForward:  t.canGoForward,
		ConsoleErrors: consoleErrs,
		NetworkErrors: netErrs,
		HumanControl:  t.humanControl,
		PendingDialog: copyDialog(t.dialog),
	}
}

func (t *TabSession) initDomains(ctx context.Context) error {
	for _, m := range []string{"Page.enable", "Runtime.enable", "Network.enable", "DOM.enable"} {
		if err := t.cdp.Call(ctx, t.CDPSessionID, m, nil, nil); err != nil {
			return err
		}
	}
	return t.setViewport(ctx, t.viewport.Width, t.viewport.Height)
}

func (t *TabSession) setViewport(ctx context.Context, width, height int) error {
	return t.setViewportWithScale(ctx, width, height, 0)
}

func (t *TabSession) setViewportWithScale(ctx context.Context, width, height int, scale float64) error {
	if width < MinViewportWidth || width > MaxViewportWidth || height < MinViewportHeight || height > MaxViewportHeight {
		return newError(ErrExecutionError, "none",
			fmt.Sprintf("viewport %dx%d out of allowed bounds (%d-%d x %d-%d)",
				width, height, MinViewportWidth, MaxViewportWidth, MinViewportHeight, MaxViewportHeight))
	}
	t.mu.Lock()
	dpr := t.deviceScale
	t.mu.Unlock()
	if scale > 0 {
		if scale >= 1.5 {
			dpr = 2
		} else {
			dpr = 1
		}
	}
	if dpr <= 0 {
		dpr = 1
	}
	err := t.cdp.Call(ctx, t.CDPSessionID, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             width,
		"height":            height,
		"deviceScaleFactor": dpr,
		"mobile":            width <= 500,
	}, nil)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.viewport = Viewport{Width: width, Height: height}
	t.deviceScale = dpr
	t.mu.Unlock()
	return nil
}

func (t *TabSession) stopLoading(ctx context.Context) error {
	t.touch()
	err := t.cdp.Call(ctx, t.CDPSessionID, "Page.stopLoading", nil, nil)
	t.markLoadStopped()
	return err
}

func (t *TabSession) markLoading() {
	t.mu.Lock()
	t.loading = true
	t.navSeq++
	t.mu.Unlock()
}

func (t *TabSession) markNavigated(newURL string) {
	t.mu.Lock()
	if newURL != "" {
		t.url = newURL
	}
	t.navSeq++
	t.mu.Unlock()
}

func (t *TabSession) markLoadStopped() {
	t.mu.Lock()
	t.loading = false
	t.navSeq++
	t.mu.Unlock()
}

func (t *TabSession) navSnapshot() (uint64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.navSeq, t.loading
}

func (t *TabSession) navigate(ctx context.Context, rawURL string, cfg Config) (PageState, error) {
	t.touch()
	if err := ValidateNavigationURL(rawURL, cfg); err != nil {
		return PageState{}, err
	}
	beforeSeq, _ := t.navSnapshot()
	var navOut struct {
		ErrorText string `json:"errorText"`
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Page.navigate", map[string]any{"url": rawURL}, &navOut); err != nil {
		return PageState{}, err
	}
	if navOut.ErrorText != "" {
		return PageState{}, newError(ErrExecutionError, "none", fmt.Sprintf("navigation failed: %s", navOut.ErrorText))
	}
	_ = t.waitForLoadAfter(ctx, beforeSeq, 5*time.Second)
	return t.getState(ctx)
}

func (t *TabSession) waitForLoad(ctx context.Context, budget time.Duration) error {
	return t.waitForLoadAfter(ctx, 0, budget)
}

func (t *TabSession) waitForLoadAfter(ctx context.Context, beforeSeq uint64, budget time.Duration) error {
	if budget <= 0 {
		budget = DefaultActionTimeout
	}
	deadline := time.Now().Add(budget)
	startedAt := time.Now()
	for {
		seq, loading := t.navSnapshot()
		// If we know a navigation was requested (beforeSeq > 0), wait briefly for load
		// events to start/finish rather than immediately returning on the previous page's readyState.
		if beforeSeq > 0 {
			if loading {
				// Still actively loading the new document; keep waiting until stopped or deadline.
			} else if seq > beforeSeq {
				var ready string
				if err := t.evalValue(ctx, "document.readyState", &ready); err == nil && (ready == "interactive" || ready == "complete") {
					return nil
				}
			} else if time.Since(startedAt) >= 200*time.Millisecond {
				// Mock CDP or same-document hash navigation never emitted frameStartedLoading.
				var ready string
				if err := t.evalValue(ctx, "document.readyState", &ready); err == nil && (ready == "interactive" || ready == "complete") {
					return nil
				}
			}
		} else {
			if !loading {
				var ready string
				if err := t.evalValue(ctx, "document.readyState", &ready); err == nil && (ready == "interactive" || ready == "complete") {
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return newError(ErrTimeout, "none", "timed out waiting for document.readyState")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(60 * time.Millisecond):
		}
	}
}

func (t *TabSession) back(ctx context.Context) (PageState, error) {
	return t.navigateOffset(ctx, -1)
}

func (t *TabSession) forward(ctx context.Context) (PageState, error) {
	return t.navigateOffset(ctx, +1)
}

func (t *TabSession) navigateOffset(ctx context.Context, delta int) (PageState, error) {
	t.touch()
	var hist struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Page.getNavigationHistory", nil, &hist); err != nil {
		return PageState{}, err
	}
	nextIdx := hist.CurrentIndex + delta
	if nextIdx < 0 || nextIdx >= len(hist.Entries) {
		return t.getState(ctx)
	}
	beforeSeq, _ := t.navSnapshot()
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Page.navigateToHistoryEntry", map[string]any{
		"entryId": hist.Entries[nextIdx].ID,
	}, nil); err != nil {
		return PageState{}, err
	}
	_ = t.waitForLoadAfter(ctx, beforeSeq, 3*time.Second)
	return t.getState(ctx)
}

func (t *TabSession) reload(ctx context.Context) (PageState, error) {
	t.touch()
	beforeSeq, _ := t.navSnapshot()
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Page.reload", nil, nil); err != nil {
		return PageState{}, err
	}
	_ = t.waitForLoadAfter(ctx, beforeSeq, 5*time.Second)
	return t.getState(ctx)
}

func (t *TabSession) refreshNavigationHistory(ctx context.Context) (bool, bool) {
	var hist struct {
		CurrentIndex int   `json:"currentIndex"`
		Entries      []any `json:"entries"`
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Page.getNavigationHistory", nil, &hist); err != nil {
		t.mu.Lock()
		cb, cf := t.canGoBack, t.canGoForward
		t.mu.Unlock()
		return cb, cf
	}
	canBack := hist.CurrentIndex > 0
	canForward := hist.CurrentIndex >= 0 && hist.CurrentIndex < len(hist.Entries)-1
	t.mu.Lock()
	t.canGoBack = canBack
	t.canGoForward = canForward
	t.mu.Unlock()
	return canBack, canForward
}

func (t *TabSession) getState(ctx context.Context) (PageState, error) {
	t.touch()
	t.mu.Lock()
	dlg := copyDialog(t.dialog)
	cachedURL, cachedTitle, cachedVP := t.url, t.title, t.viewport
	cachedBack, cachedForward := t.canGoBack, t.canGoForward
	t.mu.Unlock()
	if dlg != nil {
		return PageState{
			TabID:         t.TabID,
			URL:           cachedURL,
			Title:         cachedTitle,
			CanGoBack:     cachedBack,
			CanGoForward:  cachedForward,
			Viewport:      cachedVP,
			PendingDialog: dlg,
		}, nil
	}

	var jsState struct {
		URL         string `json:"url"`
		Title       string `json:"title"`
		ScrollX     int    `json:"scroll_x"`
		ScrollY     int    `json:"scroll_y"`
		InnerWidth  int    `json:"inner_width"`
		InnerHeight int    `json:"inner_height"`
	}
	script := `(function(){return {url:location.href,title:document.title||'',scroll_x:Math.round(window.scrollX||0),scroll_y:Math.round(window.scrollY||0),inner_width:window.innerWidth||0,inner_height:window.innerHeight||0};})()`
	if err := t.evalValue(ctx, script, &jsState); err != nil {
		return PageState{}, err
	}

	canBack, canForward := t.refreshNavigationHistory(ctx)

	t.mu.Lock()
	if jsState.URL != "" {
		t.url = jsState.URL
	}
	t.title = jsState.Title
	vp := t.viewport
	if jsState.InnerWidth > 0 && jsState.InnerHeight > 0 {
		vp = Viewport{Width: jsState.InnerWidth, Height: jsState.InnerHeight}
		t.viewport = vp
	}
	dlg = copyDialog(t.dialog)
	t.mu.Unlock()

	return PageState{
		TabID:         t.TabID,
		URL:           jsState.URL,
		Title:         jsState.Title,
		CanGoBack:     canBack,
		CanGoForward:  canForward,
		ScrollX:       jsState.ScrollX,
		ScrollY:       jsState.ScrollY,
		Viewport:      vp,
		PendingDialog: dlg,
	}, nil
}

func (t *TabSession) snapshot(ctx context.Context, selector string, maxElements int, includeHidden bool) (Snapshot, error) {
	t.touch()
	var snap Snapshot
	if err := t.evalValue(ctx, BuildSnapshotScript(selector, maxElements, includeHidden), &snap); err != nil {
		return Snapshot{}, err
	}
	t.mu.Lock()
	if snap.URL != "" {
		t.url = snap.URL
	}
	if snap.Title != "" {
		t.title = snap.Title
	}
	errCount := 0
	for _, c := range t.console {
		if c.Level == "error" {
			errCount++
		}
	}
	snap.ConsoleErrorsCount = errCount
	if snap.DOM == nil {
		snap.DOM = []SnapshotDOMNode{}
	}
	if snap.Elements == nil {
		snap.Elements = []SnapshotElement{}
	}
	t.mu.Unlock()
	return snap, nil
}

func (t *TabSession) captureScreenshot(ctx context.Context, fullPage bool, annotate bool) (string, string, error) {
	t.touch()
	if annotate {
		// Ensure __nexRefs is populated, then inject temporary high-contrast [eN] badges.
		_ = t.evalValue(ctx, buildAnnotateOverlayScript(), nil)
		defer func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = t.evalValue(cleanCtx, `var n=document.getElementById('__nex_som_overlay');if(n)n.remove();`, nil)
		}()
	}
	params := map[string]any{
		"format":  "jpeg",
		"quality": 82,
	}
	if fullPage {
		params["captureBeyondViewport"] = true
	}
	var out struct {
		Data string `json:"data"`
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Page.captureScreenshot", params, &out); err != nil {
		return "", "", err
	}
	return out.Data, "image/jpeg", nil
}

func buildAnnotateOverlayScript() string {
	return `(function(){
var prev=document.getElementById('__nex_som_overlay');
if(prev)prev.remove();
if(!window.__nexRefs||window.__nexRefs.size===0){
  ` + BuildSnapshotScript("", defaultMaxSnapshotElements, false) + `;
}
if(!window.__nexRefs||window.__nexRefs.size===0)return 0;
var host=document.createElement('div');
host.id='__nex_som_overlay';
host.style.cssText='position:fixed;inset:0;pointer-events:none;z-index:2147483647;';
function frameOffsetFor(el){
  var ox=0;var oy=0;
  try{
    var win=el.ownerDocument.defaultView;
    while(win&&win!==window&&win.frameElement){
      var fr=win.frameElement.getBoundingClientRect();
      ox+=fr.left;oy+=fr.top;
      win=win.parent;
    }
  }catch(e){}
  return {ox:ox,oy:oy};
}
var placed=0;
window.__nexRefs.forEach(function(el,ref){
  try{
    if(!el||!el.isConnected)return;
    var r=el.getBoundingClientRect();
    if(r.width<=0||r.height<=0)return;
    var off=frameOffsetFor(el);
    var left=Math.round(r.left+off.ox);
    var top=Math.round(r.top+off.oy);
    if(top+r.height<0||top>window.innerHeight||left+r.width<0||left>window.innerWidth)return;
    var box=document.createElement('div');
    box.style.cssText='position:fixed;left:'+left+'px;top:'+top+'px;width:'+Math.round(r.width)+'px;height:'+Math.round(r.height)+'px;border:2px solid #ef4444;box-sizing:border-box;pointer-events:none;';
    var badge=document.createElement('span');
    badge.textContent=ref;
    badge.style.cssText='position:absolute;top:-1px;left:-1px;background:#ef4444;color:#fff;font:700 11px/1.2 ui-monospace,SFMono-Regular,Menlo,monospace;padding:1px 4px;border-radius:2px;white-space:nowrap;';
    box.appendChild(badge);
    host.appendChild(box);
    placed++;
  }catch(e){}
});
document.documentElement.appendChild(host);
return placed;
})()`
}

// rawCDP executes an arbitrary CDP command on this tab session (escape hatch).
func (t *TabSession) rawCDP(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	t.touch()
	m := strings.TrimSpace(method)
	if m == "" {
		return nil, newError(ErrExecutionError, "none", "method is required for cdp action")
	}
	lower := strings.ToLower(m)
	if lower == "browser.close" || lower == "browser.crash" || lower == "browser.crashgpuprocess" {
		return nil, newError(ErrPermissionDenied, "none", fmt.Sprintf("CDP method %q is blocked to protect the managed browser process", m))
	}
	var out json.RawMessage
	targetSession := t.CDPSessionID
	if strings.HasPrefix(lower, "browser.") || strings.HasPrefix(lower, "target.") {
		targetSession = ""
	}
	if err := t.cdp.Call(ctx, targetSession, m, params, &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		out = json.RawMessage(`{}`)
	}
	return out, nil
}

func (t *TabSession) evalValue(ctx context.Context, expression string, out any) error {
	if err := t.checkDialogBlocked(); err != nil {
		return err
	}
	var res struct {
		Result struct {
			Type        string          `json:"type"`
			Subtype     string          `json:"subtype"`
			Value       json.RawMessage `json:"value"`
			Description string          `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	err := t.cdp.Call(ctx, t.CDPSessionID, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	}, &res)
	if err != nil {
		return err
	}
	if res.ExceptionDetails != nil {
		msg := res.ExceptionDetails.Text
		if res.ExceptionDetails.Exception != nil && res.ExceptionDetails.Exception.Description != "" {
			msg = res.ExceptionDetails.Exception.Description
		}
		return newError(ErrExecutionError, "uncertain", fmt.Sprintf("page JS error: %s", msg))
	}
	if out != nil && len(res.Result.Value) > 0 {
		return json.Unmarshal(res.Result.Value, out)
	}
	return nil
}

type resolvedPoint struct {
	Found    bool    `json:"found"`
	Disabled bool    `json:"disabled"`
	Occluded bool    `json:"occluded"`
	Occluder string  `json:"occluder"`
	CX       float64 `json:"cx"`
	CY       float64 `json:"cy"`
	Reason   string  `json:"reason"`
}

func (t *TabSession) resolvePoint(ctx context.Context, target TargetSpec) (float64, float64, error) {
	if target.X != nil && target.Y != nil {
		return *target.X, *target.Y, nil
	}
	if !target.hasLocator() {
		return 0, 0, newError(ErrExecutionError, "none", "target must specify ref, selector, role, text, or x/y coordinates")
	}

	script := buildResolveTargetScript(target)
	deadline := time.Now().Add(2 * time.Second)
	for {
		var rp resolvedPoint
		if err := t.evalValue(ctx, script, &rp); err != nil {
			return 0, 0, err
		}
		if rp.Found {
			if rp.Disabled {
				return 0, 0, newError(ErrExecutionError, "none", "target element is disabled")
			}
			return rp.CX, rp.CY, nil
		}
		// Never retry missing snapshot ref (except when transiently occluded while modal animates away).
		if target.Ref != "" && !rp.Occluded {
			return 0, 0, newError(ErrRefNotFound, "none", fmt.Sprintf("snapshot ref %q is no longer in the DOM; run snapshot again", target.Ref))
		}
		if time.Now().After(deadline) {
			if rp.Occluded {
				return 0, 0, newError(ErrExecutionError, "none", fmt.Sprintf("target element is occluded by %s", rp.Occluder))
			}
			return 0, 0, newError(ErrRefNotFound, "none", fmt.Sprintf("target element not found or not visible (%s)", rp.Reason))
		}
		select {
		case <-ctx.Done():
			return 0, 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// jsTargetLocatorPrelude injects shared DOM lookup helpers that traverse Open Shadow DOM
// and same-origin iframes for ref, CSS selector, ARIA role+name, and visible text.
const jsTargetLocatorPrelude = `
function __nexAllDocs(){
  var docs=[document];
  function visit(root){
    if(!root||typeof root.querySelectorAll!=='function')return;
    var iframes=root.querySelectorAll('iframe');
    for(var i=0;i<iframes.length;i++){
      try{if(iframes[i].contentDocument){docs.push(iframes[i].contentDocument);visit(iframes[i].contentDocument);}}catch(e){}
    }
    var all=root.querySelectorAll('*');
    for(var j=0;j<all.length;j++){if(all[j].shadowRoot)visit(all[j].shadowRoot);}
  }
  visit(document);
  return docs;
}
function __nexQueryAllDeep(selector){
  var out=[];
  function scan(root){
    if(!root||typeof root.querySelectorAll!=='function')return;
    try{
      var list=root.querySelectorAll(selector);
      for(var i=0;i<list.length;i++)out.push(list[i]);
    }catch(e){}
    var all=root.querySelectorAll('*');
    for(var j=0;j<all.length;j++){
      if(all[j].shadowRoot)scan(all[j].shadowRoot);
      if(all[j].tagName==='IFRAME'){
        try{if(all[j].contentDocument)scan(all[j].contentDocument);}catch(e){}
      }
    }
  }
  scan(document);
  return out;
}
function __nexImplicitRole(el){
  var tag=(el.tagName||'').toLowerCase();
  if(tag==='a'&&el.getAttribute('href')!=null)return 'link';
  if(tag==='button'||tag==='summary')return 'button';
  if(tag==='select')return 'combobox';
  if(tag==='textarea')return 'textbox';
  if(tag==='input'){
    var ty=(el.getAttribute('type')||'text').toLowerCase();
    if(ty==='checkbox')return 'checkbox';
    if(ty==='radio')return 'radio';
    if(ty==='button'||ty==='submit'||ty==='reset')return 'button';
    if(ty==='search')return 'searchbox';
    return 'textbox';
  }
  return '';
}
function __nexAccName(el){
  var n=el.getAttribute('aria-label')||el.getAttribute('alt')||el.getAttribute('title')||el.getAttribute('placeholder')||'';
  if(!n&&el.id&&el.ownerDocument){
    try{var lbl=el.ownerDocument.querySelector('label[for="'+CSS.escape(el.id)+'"]');if(lbl)n=lbl.innerText||lbl.textContent||'';}catch(e){}
  }
  if(!n)n=el.innerText||el.textContent||'';
  return String(n||'').trim().replace(/\s+/g,' ');
}
function __nexFindTarget(ref,sel,role,name,txt){
  if(ref){
    var el=(window.__nexRefs&&window.__nexRefs.get(ref))||null;
    if(!el||!el.isConnected)return {el:null,reason:'ref_missing'};
    return {el:el};
  }
  if(sel){
    var matches=__nexQueryAllDeep(sel);
    if(!matches.length)return {el:null,reason:'selector_not_found'};
    for(var i=0;i<matches.length;i++){
      var r=matches[i].getBoundingClientRect();
      if(r.width>0&&r.height>0)return {el:matches[i]};
    }
    return {el:matches[0]};
  }
  if(role){
    var wantRole=String(role).toLowerCase().trim();
    var wantName=String(name||'').trim();
    var wantNameLow=wantName.toLowerCase();
    var candidates=__nexQueryAllDeep('a[href],button,input,textarea,select,summary,[role],[contenteditable]');
    var exact=null;var partial=null;
    for(var k=0;k<candidates.length;k++){
      var c=candidates[k];
      var cr=c.getBoundingClientRect();
      if(cr.width<=0||cr.height<=0)continue;
      var rRole=(c.getAttribute('role')||__nexImplicitRole(c)).toLowerCase();
      if(rRole!==wantRole)continue;
      if(!wantName){return {el:c};}
      var cn=__nexAccName(c);
      var cnLow=cn.toLowerCase();
      if(cnLow===wantNameLow){exact=c;break;}
      if(!partial&&cnLow.indexOf(wantNameLow)>=0){partial=c;}
    }
    if(exact||partial)return {el:exact||partial};
    return {el:null,reason:'role_not_found'};
  }
  if(txt){
    var needle=String(txt).trim();
    var all=__nexQueryAllDeep('a,button,input,textarea,select,[role],label,summary,h1,h2,h3,h4,span,div');
    var exactT=null;var partialT=null;
    for(var m=0;m<all.length;m++){
      var node=all[m];
      var nr=node.getBoundingClientRect();
      if(nr.width<=0||nr.height<=0)continue;
      var t=__nexAccName(node);
      if(t===needle){if(exactT)return {el:null,reason:'multiple_text_matches'};exactT=node;}
      else if(!exactT&&t.indexOf(needle)>=0&&!partialT){partialT=node;}
    }
    if(exactT||partialT)return {el:exactT||partialT};
    return {el:null,reason:'text_not_found'};
  }
  return {el:null,reason:'no_locator'};
}
`

func buildResolveTargetScript(target TargetSpec) string {
	return fmt.Sprintf(`(function(){
%s
function frameOffsetFor(el){
  var ox=0;var oy=0;
  try{
    var win=el.ownerDocument.defaultView;
    while(win&&win!==window&&win.frameElement){
      var fr=win.frameElement.getBoundingClientRect();
      ox+=fr.left;oy+=fr.top;
      win=win.parent;
    }
  }catch(e){}
  return {ox:ox,oy:oy};
}
function describeEl(el){
  if(!el)return 'unknown';
  var s=(el.tagName||'el').toLowerCase();
  if(el.id)s+='#'+el.id;
  if(el.className&&typeof el.className==='string'){
    var cls=el.className.trim().split(/\s+/).slice(0,2).join('.');
    if(cls)s+='.'+cls;
  }
  return '<'+s+'>';
}
function deepElementFromPoint(doc,x,y){
  var hit=doc.elementFromPoint(x,y);
  while(hit&&hit.shadowRoot&&typeof hit.shadowRoot.elementFromPoint==='function'){
    var inner=hit.shadowRoot.elementFromPoint(x,y);
    if(!inner||inner===hit)break;
    hit=inner;
  }
  return hit;
}
var res=__nexFindTarget(%s,%s,%s,%s,%s);
var el=res.el;
if(!el)return {found:false,reason:res.reason||'not_found'};
try{el.scrollIntoView({block:'center',inline:'center'});}catch(e){}
var st=el.ownerDocument.defaultView.getComputedStyle(el);
if(st&&(st.display==='none'||st.visibility==='hidden'||st.opacity==='0'))return {found:false,reason:'hidden'};
var b=el.getBoundingClientRect();
if(b.width<=0||b.height<=0)return {found:false,reason:'zero_size'};
var localX=b.left+b.width/2;
var localY=b.top+b.height/2;
var hit=deepElementFromPoint(el.ownerDocument,localX,localY);
if(hit&&hit!==el&&!el.contains(hit)&&!hit.contains(el)){
  // Also allow associated <label> covering its input.
  var isLabel=hit.tagName==='LABEL'&&(hit.control===el||(el.id&&hit.getAttribute('for')===el.id));
  if(!isLabel){
    return {found:false,occluded:true,occluder:describeEl(hit),reason:'occluded'};
  }
}
var off=frameOffsetFor(el);
return {found:true,disabled:el.disabled===true,cx:Math.round(localX+off.ox),cy:Math.round(localY+off.oy)};
})()`, jsTargetLocatorPrelude, quoteJS(target.Ref), quoteJS(target.Selector), quoteJS(target.Role), quoteJS(target.Name), quoteJS(target.Text))
}

func (t *TabSession) click(ctx context.Context, target TargetSpec, button string, clickCount int) (string, error) {
	t.touch()
	cx, cy, err := t.resolvePoint(ctx, target)
	if err != nil {
		return "", err
	}
	if button == "" {
		button = "left"
	}
	if clickCount <= 0 {
		clickCount = 1
	}
	beforeSeq, _ := t.navSnapshot()
	if err := t.dispatchMouseSequence(ctx, cx, cy, button, clickCount); err != nil {
		return "", err
	}
	// Give triggered navigations a brief moment to start; only wait for full load if navigation actually began.
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(100 * time.Millisecond):
	}
	if seq, loading := t.navSnapshot(); loading || seq > beforeSeq {
		_ = t.waitForLoadAfter(ctx, beforeSeq, 3*time.Second)
	}
	return fmt.Sprintf("clicked (%v, %v)", cx, cy), nil
}

func (t *TabSession) hover(ctx context.Context, target TargetSpec) error {
	t.touch()
	cx, cy, err := t.resolvePoint(ctx, target)
	if err != nil {
		return err
	}
	return t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved",
		"x":    cx,
		"y":    cy,
	}, nil)
}

func (t *TabSession) dispatchMouseSequence(ctx context.Context, cx, cy float64, button string, clickCount int) error {
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": cx, "y": cy,
	}, nil); err != nil {
		return err
	}
	for c := 1; c <= clickCount; c++ {
		if err := t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
			"type": "mousePressed", "x": cx, "y": cy, "button": button, "clickCount": c,
		}, nil); err != nil {
			return err
		}
		if err := t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseReleased", "x": cx, "y": cy, "button": button, "clickCount": c,
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (t *TabSession) fill(ctx context.Context, target TargetSpec, text string, clearFirst bool) error {
	t.touch()
	cx, cy, err := t.resolvePoint(ctx, target)
	if err != nil {
		return err
	}
	if err := t.dispatchMouseSequence(ctx, cx, cy, "left", 1); err != nil {
		return err
	}
	if clearFirst {
		// Resolve the exact element directly (penetrating Shadow DOM & same-origin iframes)
		// instead of relying solely on top-level document.activeElement.
		clearScript := fmt.Sprintf(`(function(){
%s
var res=__nexFindTarget(%s,%s,%s,%s,%s);
var el=res.el||document.activeElement;
while(el&&el.shadowRoot&&el.shadowRoot.activeElement){el=el.shadowRoot.activeElement;}
if(!el)return;
try{el.focus();}catch(e){}
if('value' in el){
  var win=el.ownerDocument.defaultView||window;
  var proto=el.tagName==='TEXTAREA'?win.HTMLTextAreaElement.prototype:win.HTMLInputElement.prototype;
  var setter=Object.getOwnPropertyDescriptor(proto,'value');
  if(setter&&setter.set)setter.set.call(el,'');else el.value='';
  el.dispatchEvent(new Event('input',{bubbles:true}));
}else if(el.isContentEditable){
  el.textContent='';
  el.dispatchEvent(new Event('input',{bubbles:true}));
}
})()`, jsTargetLocatorPrelude, quoteJS(target.Ref), quoteJS(target.Selector), quoteJS(target.Role), quoteJS(target.Name), quoteJS(target.Text))
		_ = t.evalValue(ctx, clearScript, nil)
	}
	return t.cdp.Call(ctx, t.CDPSessionID, "Input.insertText", map[string]any{"text": text}, nil)
}

func (t *TabSession) typeText(ctx context.Context, text string) error {
	t.touch()
	return t.cdp.Call(ctx, t.CDPSessionID, "Input.insertText", map[string]any{"text": text}, nil)
}

func (t *TabSession) pressKey(ctx context.Context, keyCombo string) error {
	t.touch()
	parts := strings.Split(keyCombo, "+")
	mainKey := strings.TrimSpace(parts[len(parts)-1])
	mods := 0
	for _, mod := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(mod)) {
		case "alt", "option":
			mods |= 1
		case "ctrl", "control":
			mods |= 2
		case "meta", "cmd", "command":
			mods |= 4
		case "shift":
			mods |= 8
		}
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchKeyEvent", map[string]any{
		"type":                  "rawKeyDown",
		"key":                   mainKey,
		"code":                  keyCodeGuess(mainKey),
		"modifiers":             mods,
		"windowsVirtualKeyCode": virtualKeyCode(mainKey),
	}, nil); err != nil {
		return err
	}
	if mods == 0 {
		if mainKey == "Enter" {
			_ = t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchKeyEvent", map[string]any{
				"type": "char",
				"text": "\r",
			}, nil)
		} else if len([]rune(mainKey)) == 1 {
			_ = t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchKeyEvent", map[string]any{
				"type": "char",
				"text": mainKey,
			}, nil)
		}
	}
	return t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchKeyEvent", map[string]any{
		"type":                  "keyUp",
		"key":                   mainKey,
		"code":                  keyCodeGuess(mainKey),
		"modifiers":             mods,
		"windowsVirtualKeyCode": virtualKeyCode(mainKey),
	}, nil)
}

func (t *TabSession) selectOption(ctx context.Context, target TargetSpec, values []string) error {
	t.touch()
	valJSON, _ := json.Marshal(values)
	script := fmt.Sprintf(`(function(){
%s
var res=__nexFindTarget(%s,%s,%s,%s,%s);
var el=res.el;
var vals=%s;
if(!el||el.tagName!=='SELECT')return false;
for(var i=0;i<el.options.length;i++){
  el.options[i].selected=vals.indexOf(el.options[i].value)>=0||vals.indexOf(el.options[i].text)>=0;
}
el.dispatchEvent(new Event('input',{bubbles:true}));
el.dispatchEvent(new Event('change',{bubbles:true}));
return true;
})()`, jsTargetLocatorPrelude, quoteJS(target.Ref), quoteJS(target.Selector), quoteJS(target.Role), quoteJS(target.Name), quoteJS(target.Text), string(valJSON))
	var ok bool
	if err := t.evalValue(ctx, script, &ok); err != nil {
		return err
	}
	if !ok {
		return newError(ErrRefNotFound, "none", "select element not found")
	}
	return nil
}

func (t *TabSession) setChecked(ctx context.Context, target TargetSpec, checked bool) error {
	t.touch()
	script := fmt.Sprintf(`(function(){
%s
var res=__nexFindTarget(%s,%s,%s,%s,%s);
var el=res.el;
if(!el)return {ok:false};
return {ok:true,current:el.checked===true};
})()`, jsTargetLocatorPrelude, quoteJS(target.Ref), quoteJS(target.Selector), quoteJS(target.Role), quoteJS(target.Name), quoteJS(target.Text))
	var st struct {
		OK      bool `json:"ok"`
		Current bool `json:"current"`
	}
	if err := t.evalValue(ctx, script, &st); err != nil {
		return err
	}
	if !st.OK {
		return newError(ErrRefNotFound, "none", "checkbox/radio element not found")
	}
	if st.Current == checked {
		return nil
	}
	_, err := t.click(ctx, target, "left", 1)
	return err
}

func (t *TabSession) scroll(ctx context.Context, target TargetSpec, direction string, deltaX, deltaY float64) error {
	t.touch()
	if deltaX == 0 && deltaY == 0 {
		switch strings.ToLower(direction) {
		case "up":
			deltaY = -480
		case "down", "":
			deltaY = 480
		case "left":
			deltaX = -480
		case "right":
			deltaX = 480
		}
	}
	t.mu.Lock()
	cx := float64(t.viewport.Width) / 2
	cy := float64(t.viewport.Height) / 2
	t.mu.Unlock()
	if target.hasLocator() {
		px, py, err := t.resolvePoint(ctx, target)
		if err != nil {
			return err
		}
		cx, cy = px, py
	}
	return t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
		"type":   "mouseWheel",
		"x":      cx,
		"y":      cy,
		"deltaX": deltaX,
		"deltaY": deltaY,
	}, nil)
}

func (t *TabSession) drag(ctx context.Context, from, to TargetSpec) error {
	t.touch()
	fx, fy, err := t.resolvePoint(ctx, from)
	if err != nil {
		return err
	}
	tx, ty, err := t.resolvePoint(ctx, to)
	if err != nil {
		return err
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": fx, "y": fy,
	}, nil); err != nil {
		return err
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
		"type": "mousePressed", "x": fx, "y": fy, "button": "left", "buttons": 1, "clickCount": 1,
	}, nil); err != nil {
		return err
	}
	steps := 8
	for i := 1; i <= steps; i++ {
		nx := fx + (tx-fx)*float64(i)/float64(steps)
		ny := fy + (ty-fy)*float64(i)/float64(steps)
		_ = t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "x": nx, "y": ny, "button": "left", "buttons": 1,
		}, nil)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
	return t.cdp.Call(ctx, t.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseReleased", "x": tx, "y": ty, "button": "left", "buttons": 0, "clickCount": 1,
	}, nil)
}

func (t *TabSession) uploadFiles(ctx context.Context, workDir string, target TargetSpec, paths []string) error {
	t.touch()
	if err := t.checkDialogBlocked(); err != nil {
		return err
	}
	if len(paths) == 0 {
		return newError(ErrExecutionError, "none", "paths must not be empty")
	}
	var resolved []string
	absWork, _ := filepath.Abs(workDir)
	for _, p := range paths {
		cand := p
		if !filepath.IsAbs(cand) && workDir != "" {
			cand = filepath.Join(workDir, cand)
		}
		absPath, err := filepath.Abs(cand)
		if err != nil {
			return newError(ErrExecutionError, "none", err.Error())
		}
		if absWork != "" && !strings.HasPrefix(absPath, absWork+string(filepath.Separator)) && absPath != absWork {
			return newError(ErrPermissionDenied, "none", fmt.Sprintf("upload path %q is outside workspace root", p))
		}
		resolved = append(resolved, absPath)
	}

	// Prefer Runtime.evaluate -> DOM.requestNode so ref, role/name, text, Shadow DOM, and CSS selectors all work.
	if !target.hasLocator() {
		target.Selector = `input[type="file"]`
	}
	findExpr := fmt.Sprintf(`(function(){
%s
var res=__nexFindTarget(%s,%s,%s,%s,%s);
return res.el||null;
})()`, jsTargetLocatorPrelude, quoteJS(target.Ref), quoteJS(target.Selector), quoteJS(target.Role), quoteJS(target.Name), quoteJS(target.Text))

	var evalRes struct {
		Result struct {
			ObjectID string `json:"objectId"`
		} `json:"result"`
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "Runtime.evaluate", map[string]any{
		"expression":    findExpr,
		"returnByValue": false,
	}, &evalRes); err == nil && evalRes.Result.ObjectID != "" {
		// Ensure DOM document is initialized before DOM.requestNode.
		_ = t.cdp.Call(ctx, t.CDPSessionID, "DOM.getDocument", map[string]any{"depth": 0}, nil)
		var reqNode struct {
			NodeID int `json:"nodeId"`
		}
		if err := t.cdp.Call(ctx, t.CDPSessionID, "DOM.requestNode", map[string]any{
			"objectId": evalRes.Result.ObjectID,
		}, &reqNode); err == nil && reqNode.NodeID != 0 {
			return t.cdp.Call(ctx, t.CDPSessionID, "DOM.setFileInputFiles", map[string]any{
				"nodeId": reqNode.NodeID,
				"files":  resolved,
			}, nil)
		}
		// Fallback to passing objectId directly to DOM.setFileInputFiles (supported in modern Chromium).
		if err := t.cdp.Call(ctx, t.CDPSessionID, "DOM.setFileInputFiles", map[string]any{
			"objectId": evalRes.Result.ObjectID,
			"files":    resolved,
		}, nil); err == nil {
			return nil
		}
	}

	// Fallback for minimal mock CDP servers that only implement DOM.getDocument + DOM.querySelector.
	var doc struct {
		Root struct {
			NodeID int `json:"nodeId"`
		} `json:"root"`
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "DOM.getDocument", map[string]any{"depth": 0}, &doc); err != nil {
		return err
	}
	sel := target.Selector
	if sel == "" {
		sel = `input[type="file"]`
	}
	var q struct {
		NodeID int `json:"nodeId"`
	}
	if err := t.cdp.Call(ctx, t.CDPSessionID, "DOM.querySelector", map[string]any{
		"nodeId":   doc.Root.NodeID,
		"selector": sel,
	}, &q); err != nil {
		return err
	}
	if q.NodeID == 0 {
		return newError(ErrRefNotFound, "none", fmt.Sprintf("file input not found for target (ref=%q selector=%q)", target.Ref, sel))
	}
	return t.cdp.Call(ctx, t.CDPSessionID, "DOM.setFileInputFiles", map[string]any{
		"nodeId": q.NodeID,
		"files":  resolved,
	}, nil)
}

func (t *TabSession) handleDialog(ctx context.Context, accept bool, promptText string) error {
	t.touch()
	params := map[string]any{"accept": accept}
	if promptText != "" {
		params["promptText"] = promptText
	}
	err := t.cdp.Call(ctx, t.CDPSessionID, "Page.handleJavaScriptDialog", params, nil)
	if err == nil {
		t.mu.Lock()
		t.dialog = nil
		t.mu.Unlock()
	}
	return err
}

func (t *TabSession) waitFor(ctx context.Context, mode, value string, timeoutMS int) error {
	t.touch()
	if timeoutMS <= 0 || timeoutMS > 5000 {
		timeoutMS = 5000
	}
	budget := time.Duration(timeoutMS) * time.Millisecond
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "load":
		return t.waitForLoad(ctx, budget)
	case "timeout":
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(budget):
			return nil
		}
	case "selector":
		deadline := time.Now().Add(budget)
		script := fmt.Sprintf(`Boolean(document.querySelector(%s))`, quoteJS(value))
		for {
			var found bool
			if err := t.evalValue(ctx, script, &found); err == nil && found {
				return nil
			}
			if time.Now().After(deadline) {
				return newError(ErrTimeout, "none", fmt.Sprintf("timed out waiting for selector %q", value))
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	case "text":
		deadline := time.Now().Add(budget)
		script := fmt.Sprintf(`Boolean(document.body && (document.body.innerText||'').indexOf(%s)>=0)`, quoteJS(value))
		for {
			var found bool
			if err := t.evalValue(ctx, script, &found); err == nil && found {
				return nil
			}
			if time.Now().After(deadline) {
				return newError(ErrTimeout, "none", fmt.Sprintf("timed out waiting for text %q", value))
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	case "url":
		deadline := time.Now().Add(budget)
		for {
			var cur string
			if err := t.evalValue(ctx, "location.href", &cur); err == nil && strings.Contains(cur, value) {
				return nil
			}
			if time.Now().After(deadline) {
				return newError(ErrTimeout, "none", fmt.Sprintf("timed out waiting for URL containing %q", value))
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	default:
		return newError(ErrExecutionError, "none", fmt.Sprintf("unknown wait mode %q", mode))
	}
}

func (t *TabSession) pushConsole(entry ConsoleEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.console = append(t.console, entry)
	if len(t.console) > MaxConsoleEntries {
		t.console = t.console[len(t.console)-MaxConsoleEntries:]
	}
}

func (t *TabSession) consoleEntries(level string) []ConsoleEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	if level == "" {
		return append([]ConsoleEntry(nil), t.console...)
	}
	var out []ConsoleEntry
	for _, c := range t.console {
		if strings.EqualFold(c.Level, level) {
			out = append(out, c)
		}
	}
	return out
}

func (t *TabSession) recordNetworkRequest(requestID, reqURL, method, resType string) {
	if requestID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pendingReqs == nil {
		t.pendingReqs = make(map[string]pendingNetworkReq)
	}
	if len(t.pendingReqs) >= maxPendingNetworkReqs {
		t.pendingReqs = make(map[string]pendingNetworkReq)
	}
	t.pendingReqs[requestID] = pendingNetworkReq{
		URL:    reqURL,
		Method: method,
		Type:   resType,
	}
}

func (t *TabSession) lookupNetworkRequest(requestID string, remove bool) (pendingNetworkReq, bool) {
	if requestID == "" {
		return pendingNetworkReq{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	req, ok := t.pendingReqs[requestID]
	if ok && remove {
		delete(t.pendingReqs, requestID)
	}
	return req, ok
}

func (t *TabSession) pushNetwork(entry NetworkEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.network = append(t.network, entry)
	if len(t.network) > MaxNetworkEntries {
		t.network = t.network[len(t.network)-MaxNetworkEntries:]
	}
}

func (t *TabSession) networkEntries(failedOnly bool) []NetworkEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !failedOnly {
		return append([]NetworkEntry(nil), t.network...)
	}
	var out []NetworkEntry
	for _, n := range t.network {
		if n.Status >= 400 || n.ErrorText != "" {
			out = append(out, n)
		}
	}
	return out
}

func keyCodeGuess(k string) string {
	switch k {
	case "Enter", "Escape", "Backspace", "Tab", "Delete", "Insert",
		"Home", "End", "PageUp", "PageDown",
		"ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight",
		"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12":
		return k
	case " ":
		return "Space"
	case "Control", "Ctrl":
		return "ControlLeft"
	case "Shift":
		return "ShiftLeft"
	case "Alt":
		return "AltLeft"
	case "Meta", "Cmd", "Command":
		return "MetaLeft"
	}
	if len(k) == 1 {
		c := strings.ToUpper(k)
		if c >= "A" && c <= "Z" {
			return "Key" + c
		}
		if c >= "0" && c <= "9" {
			return "Digit" + c
		}
	}
	return k
}

func virtualKeyCode(k string) int {
	switch k {
	case "Backspace":
		return 8
	case "Tab":
		return 9
	case "Enter":
		return 13
	case "Shift":
		return 16
	case "Control", "Ctrl":
		return 17
	case "Alt":
		return 18
	case "Escape":
		return 27
	case " ":
		return 32
	case "PageUp":
		return 33
	case "PageDown":
		return 34
	case "End":
		return 35
	case "Home":
		return 36
	case "ArrowLeft":
		return 37
	case "ArrowUp":
		return 38
	case "ArrowRight":
		return 39
	case "ArrowDown":
		return 40
	case "Insert":
		return 45
	case "Delete":
		return 46
	case "Meta", "Cmd", "Command":
		return 91
	case "F1":
		return 112
	case "F2":
		return 113
	case "F3":
		return 114
	case "F4":
		return 115
	case "F5":
		return 116
	case "F6":
		return 117
	case "F7":
		return 118
	case "F8":
		return 119
	case "F9":
		return 120
	case "F10":
		return 121
	case "F11":
		return 122
	case "F12":
		return 123
	}
	if len(k) == 1 {
		r := strings.ToUpper(k)[0]
		return int(r)
	}
	return 0
}

func isSameSiteURL(a, b string) bool {
	if sameHostname(a, b) {
		return true
	}
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && ua.Host != "" && ua.Host == ub.Host
}
