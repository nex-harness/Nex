package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/tools"
)

const (
	defaultSandboxTimeoutMS  = 30_000
	maxSandboxTimeoutMS      = 120_000
	defaultMaxOutputBytes    = 16 * 1024
	maxSessionStoreQuotaByte = 256 * 1024
)

// SubCallAuthorizer enforces plugin OnToolCall hooks and PermissionGuard approvals on EVERY inner tools.* call!
type SubCallAuthorizer func(ctx context.Context, fullToolName string, readOnly bool, args json.RawMessage) error

// SessionKV provides bounded per-session store(k,v)/load(k) across multiple codemode calls without polluting LLM context.
type SessionKV struct {
	mu    sync.RWMutex
	items map[string]string
	bytes int
}

func NewSessionKV() *SessionKV {
	return &SessionKV{items: make(map[string]string)}
}

func (kv *SessionKV) Store(key string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	kv.mu.Lock()
	defer kv.mu.Unlock()
	prev := len(kv.items[key])
	nextTotal := kv.bytes - prev + len(raw)
	if nextTotal > maxSessionStoreQuotaByte {
		return errors.New("codemode store quota exceeded (256KB per session)")
	}
	kv.items[key] = string(raw)
	kv.bytes = nextTotal
	return nil
}

func (kv *SessionKV) Load(key string) any {
	kv.mu.RLock()
	raw, ok := kv.items[key]
	kv.mu.RUnlock()
	if !ok {
		return nil
	}
	var out any
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// ModelBridge provides optional access to classifier (e.g. Jev) and image generation models inside codemode scripts.
type ModelBridge struct {
	ResolveClassifier func(ctx context.Context, modelID string) (ai.ClassifierProvider, string, error)
	ResolveImage      func(ctx context.Context, modelID string) (ai.ImageProvider, string, error)
}

// BrowserCaller invokes a browser action (same JSON schema as the `browser` tool) from inside codemode scripts,
// enabling Code-First multi-step browser automation in a single LLM turn.
type BrowserCaller func(ctx context.Context, action string, args map[string]any) (string, error)

// Tool exposes the single unified `codemode` LLM tool backed by an isolated zero-privilege goja sandbox.
type Tool struct {
	pool          *Pool
	kv            *SessionKV
	authorizer    SubCallAuthorizer
	modelBridge   *ModelBridge
	browserCaller BrowserCaller
	workspacePath string
}

// NewTool constructs the `codemode` tool for a session.
func NewTool(pool *Pool, kv *SessionKV, authorizer SubCallAuthorizer) *Tool {
	if kv == nil {
		kv = NewSessionKV()
	}
	return &Tool{
		pool:       pool,
		kv:         kv,
		authorizer: authorizer,
	}
}

// SetModelBridge attaches classifier and image model resolvers to the codemode sandbox.
func (t *Tool) SetModelBridge(b *ModelBridge) {
	t.modelBridge = b
}

// SetBrowserCaller attaches the session browser executor so codemode scripts can run
// multi-step browser automation (`await browser.open(...)`, `await browser.snapshot()`,
// `await browser.click(...)`, `await browser.fill(...)`, `await browser.eval(...)`, etc.)
// in a single turn without LLM round-trips.
func (t *Tool) SetBrowserCaller(fn BrowserCaller) {
	t.browserCaller = fn
}

// SetWorkspacePath scopes `searchTools` discovery and workspace MCP visibility checks to a session workspace.
func (t *Tool) SetWorkspacePath(workspacePath string) {
	t.workspacePath = workspacePath
}

func (t *Tool) ParallelSafe() bool { return false }
func (t *Tool) Name() string       { return "codemode" }
func (t *Tool) Category() string   { return "mcp" }
func (t *Tool) IsReadOnly(_ json.RawMessage) bool {
	// Inner tools.* calls individually pass through SubCallAuthorizer!
	return true
}

func (t *Tool) Definition() ai.ToolDefinition {
	return ai.ToolDefinition{
		Name:        "codemode",
		Category:    "mcp",
		Description: "Run async JavaScript in an isolated zero-privilege goja sandbox (no fs/process/network) to discover, batch, and filter MCP, browser, or model calls.\n\n- APIs: `searchTools(query)`, `describeTool(name)`, `tools.<ns>.<tool>(args)` / `callTool(\"<ns>.<tool>\", args)`, Playwright-style `page.{goto,locator,getByRole,getByText,evaluate,snapshot,click,fill,press,type,waitForSelector,waitForText,waitForURL,waitForTimeout,console,network,downloads,cdp,tabs,newTab,switchTab,closeTab,back,forward,reload,state,screenshot}` & `browser.*` (when browser enabled), `models.{classify,generateImages}`, `text(v)`, `store(k,v)` / `load(k)`.\n- For multi-step browser flows, loops, or table/list extraction, write a `page.*` script and return only reduced results. Inner `tools.*` calls go through hooks/permissions.\n- Optional header `// @options: {\"timeout_ms\": 30000, \"max_output_bytes\": 16384}`.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"code": {
					"type": "string",
					"description": "Async JS body (supports top-level await, return, Promise.all, searchTools, describeTool, tools.<ns>.<tool>, page.*, browser.*, models.*, text, store, load)."
				}
			},
			"required": ["code"]
		}`),
	}
}

type scriptOptions struct {
	TimeoutMS      int `json:"timeout_ms"`
	MaxOutputBytes int `json:"max_output_bytes"`
}

func parseHeaderOptions(code string) scriptOptions {
	opts := scriptOptions{
		TimeoutMS:      defaultSandboxTimeoutMS,
		MaxOutputBytes: defaultMaxOutputBytes,
	}
	firstLine, _, _ := strings.Cut(strings.TrimSpace(code), "\n")
	const prefix = "// @options:"
	if strings.HasPrefix(firstLine, prefix) {
		raw := strings.TrimSpace(strings.TrimPrefix(firstLine, prefix))
		_ = json.Unmarshal([]byte(raw), &opts)
	}
	if opts.TimeoutMS <= 0 {
		opts.TimeoutMS = defaultSandboxTimeoutMS
	}
	if opts.TimeoutMS > maxSandboxTimeoutMS {
		opts.TimeoutMS = maxSandboxTimeoutMS
	}
	if opts.MaxOutputBytes <= 0 || opts.MaxOutputBytes > 64*1024 {
		opts.MaxOutputBytes = defaultMaxOutputBytes
	}
	return opts
}

func (t *Tool) Execute(ctx context.Context, _ string, rawArgs json.RawMessage, onUpdate tools.UpdateFunc) (tools.Result, error) {
	var input struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rawArgs, &input); err != nil {
		return tools.Result{Output: "invalid codemode arguments: " + err.Error(), IsError: true}, nil
	}
	if strings.TrimSpace(input.Code) == "" {
		return tools.Result{Output: "code must not be empty", IsError: true}, nil
	}

	opts := parseHeaderOptions(input.Code)
	execCtx, cancel := context.WithTimeout(ctx, time.Duration(opts.TimeoutMS)*time.Millisecond)
	defer cancel()

	// Fresh isolated zero-privilege goja VM per invocation (NO fs, NO exec, NO network, NO process!)
	vm := goja.New()
	pool := t.pool.scoped(t.workspacePath)
	vmTasks := make(chan func(), 128)
	post := func(fn func()) {
		select {
		case vmTasks <- fn:
		case <-execCtx.Done():
		}
	}
	var pendingAsync int

	// Hard preemptive CPU interruption for infinite loops (`while(true){}`)
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-execCtx.Done():
			vm.Interrupt("codemode execution timeout")
		case <-stopWatch:
		}
	}()

	var textOutputs []string
	var extraBlocks []ai.ContentBlock

	_ = vm.Set("text", func(val any) {
		switch v := val.(type) {
		case string:
			textOutputs = append(textOutputs, v)
		default:
			b, _ := json.Marshal(v)
			textOutputs = append(textOutputs, string(b))
		}
	})

	// console shim: models habitually reach for console.log; without it a ReferenceError
	// inside a try/catch whose handler also logs turns into an opaque rejection.
	consoleObj := vm.NewObject()
	for _, level := range []string{"log", "info", "debug", "warn", "error"} {
		level := level
		_ = consoleObj.Set(level, func(call goja.FunctionCall) goja.Value {
			parts := make([]string, 0, len(call.Arguments))
			for _, a := range call.Arguments {
				switch v := a.Export().(type) {
				case string:
					parts = append(parts, v)
				default:
					b, _ := json.Marshal(v)
					parts = append(parts, string(b))
				}
			}
			line := strings.Join(parts, " ")
			if level != "log" && level != "info" && level != "debug" {
				line = "[console." + level + "] " + line
			}
			textOutputs = append(textOutputs, line)
			return goja.Undefined()
		})
	}
	_ = vm.Set("console", consoleObj)

	_ = vm.Set("image", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return goja.Undefined()
		}
		if len(call.Arguments) >= 2 && call.Arguments[0].ExportType().Kind().String() == "string" {
			mime := call.Arguments[0].String()
			b64 := call.Arguments[1].String()
			if b64 != "" {
				extraBlocks = append(extraBlocks, ai.ImageBase64Block(mime, b64))
			}
			return goja.Undefined()
		}
		exp := call.Arguments[0].Export()
		switch v := exp.(type) {
		case string:
			if strings.HasPrefix(v, "data:") {
				rest := strings.TrimPrefix(v, "data:")
				if semi := strings.Index(rest, ";base64,"); semi > 0 {
					extraBlocks = append(extraBlocks, ai.ImageBase64Block(rest[:semi], rest[semi+len(";base64,"):]))
				}
			}
		case map[string]any:
			mime, _ := v["mime_type"].(string)
			if mime == "" {
				mime, _ = v["mimeType"].(string)
			}
			if mime == "" {
				mime = "image/png"
			}
			b64, _ := v["data_b64"].(string)
			if b64 == "" {
				b64, _ = v["data"].(string)
			}
			if b64 != "" {
				extraBlocks = append(extraBlocks, ai.ImageBase64Block(mime, b64))
			}
		}
		return goja.Undefined()
	})

	// Concurrency semaphore: at most 4 concurrent models.* calls per script.
	modelSem := make(chan struct{}, 4)
	modelsObj := vm.NewObject()
	_ = modelsObj.Set("classify", func(modelRef any, reqVal any) *goja.Promise {
		promise, resolve, reject := vm.NewPromise()
		if t.modelBridge == nil || t.modelBridge.ResolveClassifier == nil {
			_ = reject(vm.ToValue("no classifier model provider configured"))
			return promise
		}
		var modelID string
		switch m := modelRef.(type) {
		case string:
			modelID = m
		case map[string]any:
			modelID, _ = m["id"].(string)
		}
		rawReq, err := json.Marshal(reqVal)
		if err != nil {
			_ = reject(vm.ToValue("invalid classify request: " + err.Error()))
			return promise
		}
		var cReq ai.ClassifyRequest
		if err := json.Unmarshal(rawReq, &cReq); err != nil {
			_ = reject(vm.ToValue("invalid classify request: " + err.Error()))
			return promise
		}
		pendingAsync++
		go func() {
			var resObj any
			var resErr error
			select {
			case modelSem <- struct{}{}:
				defer func() { <-modelSem }()
				prov, resolvedModel, rErr := t.modelBridge.ResolveClassifier(execCtx, modelID)
				if rErr != nil {
					resErr = rErr
				} else {
					cReq.Model = resolvedModel
					resp, cErr := prov.Classify(execCtx, &cReq)
					if cErr != nil {
						resErr = cErr
					} else {
						b, _ := json.Marshal(resp)
						_ = json.Unmarshal(b, &resObj)
					}
				}
			case <-execCtx.Done():
				resErr = execCtx.Err()
			}
			post(func() {
				pendingAsync--
				if resErr != nil {
					_ = reject(vm.ToValue(resErr.Error()))
				} else {
					_ = resolve(resObj)
				}
			})
		}()
		return promise
	})
	_ = modelsObj.Set("generateImages", func(modelRef any, reqVal any) *goja.Promise {
		promise, resolve, reject := vm.NewPromise()
		if t.modelBridge == nil || t.modelBridge.ResolveImage == nil {
			_ = reject(vm.ToValue("no image generation provider configured"))
			return promise
		}
		var modelID string
		switch m := modelRef.(type) {
		case string:
			modelID = m
		case map[string]any:
			modelID, _ = m["id"].(string)
		}
		rawReq, err := json.Marshal(reqVal)
		if err != nil {
			_ = reject(vm.ToValue("invalid generateImages request: " + err.Error()))
			return promise
		}
		var iReq ai.ImageRequest
		if err := json.Unmarshal(rawReq, &iReq); err != nil {
			_ = reject(vm.ToValue("invalid generateImages request: " + err.Error()))
			return promise
		}
		pendingAsync++
		go func() {
			var resObj any
			var resErr error
			select {
			case modelSem <- struct{}{}:
				defer func() { <-modelSem }()
				prov, resolvedModel, rErr := t.modelBridge.ResolveImage(execCtx, modelID)
				if rErr != nil {
					resErr = rErr
				} else {
					iReq.Model = resolvedModel
					resp, gErr := prov.GenerateImages(execCtx, &iReq)
					if gErr != nil {
						resErr = gErr
					} else {
						b, _ := json.Marshal(resp)
						_ = json.Unmarshal(b, &resObj)
					}
				}
			case <-execCtx.Done():
				resErr = execCtx.Err()
			}
			post(func() {
				pendingAsync--
				if resErr != nil {
					_ = reject(vm.ToValue(resErr.Error()))
				} else {
					_ = resolve(resObj)
				}
			})
		}()
		return promise
	})
	_ = vm.Set("models", modelsObj)

	// Expose `browser` and Playwright-style `page` Code-First helpers for batch multi-step browser automation in a single turn.
	browserObj := vm.NewObject()
	unwrapUntrusted := func(s string) string {
		trimmed := strings.TrimSpace(s)
		if !strings.HasPrefix(trimmed, "[UNTRUSTED_PAGE_CONTENT ") {
			return s
		}
		nl := strings.IndexByte(trimmed, '\n')
		end := strings.LastIndex(trimmed, "\n[/UNTRUSTED_PAGE_CONTENT]")
		if nl > 0 && end > nl {
			return strings.TrimSpace(trimmed[nl+1 : end])
		}
		return s
	}
	invokeBrowser := func(action string, args map[string]any) *goja.Promise {
		promise, resolve, reject := vm.NewPromise()
		if t.browserCaller == nil {
			_ = reject(vm.ToValue("browser is not enabled for this session"))
			return promise
		}
		if args == nil {
			args = map[string]any{}
		}
		pendingAsync++
		go func() {
			out, callErr := t.browserCaller(execCtx, action, args)
			post(func() {
				pendingAsync--
				if callErr != nil {
					_ = reject(vm.ToValue(callErr.Error()))
					return
				}
				raw := unwrapUntrusted(out)
				var parsed any
				if json.Unmarshal([]byte(raw), &parsed) == nil {
					_ = resolve(vm.ToValue(parsed))
				} else {
					_ = resolve(vm.ToValue(raw))
				}
			})
		}()
		return promise
	}
	toArgMap := func(v goja.Value) map[string]any {
		if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
			return map[string]any{}
		}
		if m, ok := v.Export().(map[string]any); ok {
			out := make(map[string]any, len(m))
			for k, val := range m {
				out[k] = val
			}
			return out
		}
		return map[string]any{}
	}
	isRefString := func(s string) bool {
		if len(s) < 2 || s[0] != 'e' {
			return false
		}
		for i := 1; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return false
			}
		}
		return true
	}
	applyTarget := func(m map[string]any, target goja.Value) {
		if target == nil || goja.IsUndefined(target) || goja.IsNull(target) {
			return
		}
		if s, ok := target.Export().(string); ok {
			if isRefString(s) {
				m["ref"] = s
			} else {
				m["selector"] = s
			}
			return
		}
		if tm, ok := target.Export().(map[string]any); ok {
			for _, k := range []string{"ref", "selector", "role", "name", "text", "x", "y"} {
				if v, exists := tm[k]; exists {
					m[k] = v
				}
			}
		}
	}
	snapshotHelper := func(opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		if _, hasVerbose := m["verbose"]; !hasVerbose {
			m["verbose"] = true
		}
		return invokeBrowser("snapshot", m)
	}
	evalHelper := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return vm.ToValue(invokeBrowser("eval", map[string]any{"expression": ""}))
		}
		first := call.Arguments[0]
		var expr string
		if _, isFn := goja.AssertFunction(first); isFn {
			fnSrc := first.String()
			if len(call.Arguments) >= 2 && !goja.IsUndefined(call.Arguments[1]) {
				argJSON, _ := json.Marshal(call.Arguments[1].Export())
				expr = fmt.Sprintf("((%s)(%s))", fnSrc, string(argJSON))
			} else {
				expr = fmt.Sprintf("((%s)())", fnSrc)
			}
		} else {
			expr = first.String()
		}
		return vm.ToValue(invokeBrowser("eval", map[string]any{"expression": expr}))
	}

	_ = browserObj.Set("call", func(action string, args goja.Value) *goja.Promise {
		return invokeBrowser(action, toArgMap(args))
	})
	_ = browserObj.Set("open", func(url string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		m["url"] = url
		return invokeBrowser("open", m)
	})
	_ = browserObj.Set("snapshot", snapshotHelper)
	_ = browserObj.Set("click", func(target goja.Value, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		applyTarget(m, target)
		return invokeBrowser("click", m)
	})
	_ = browserObj.Set("fill", func(target goja.Value, value string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		applyTarget(m, target)
		m["text"] = value
		return invokeBrowser("fill", m)
	})
	_ = browserObj.Set("eval", evalHelper)
	_ = browserObj.Set("wait", func(opts goja.Value) *goja.Promise {
		return invokeBrowser("wait", toArgMap(opts))
	})
	_ = browserObj.Set("scroll", func(direction string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		if direction != "" {
			m["direction"] = direction
		}
		return invokeBrowser("scroll", m)
	})
	_ = browserObj.Set("getState", func() *goja.Promise {
		return invokeBrowser("get_state", nil)
	})
	_ = browserObj.Set("cdp", func(method string, params goja.Value) *goja.Promise {
		m := map[string]any{"method": method}
		if p := toArgMap(params); len(p) > 0 {
			m["params"] = p
		}
		return invokeBrowser("cdp", m)
	})
	_ = browserObj.Set("downloads", func() *goja.Promise {
		return invokeBrowser("downloads", nil)
	})
	_ = vm.Set("browser", browserObj)

	// Playwright-style ergonomic `page` facade backed by the same pure-Go CDP BrowserTool.
	makeLocator := func(base map[string]any) *goja.Object {
		loc := vm.NewObject()
		mergeTarget := func(opts goja.Value) map[string]any {
			m := toArgMap(opts)
			for k, v := range base {
				m[k] = v
			}
			return m
		}
		_ = loc.Set("click", func(opts goja.Value) *goja.Promise {
			return invokeBrowser("click", mergeTarget(opts))
		})
		_ = loc.Set("dblclick", func(opts goja.Value) *goja.Promise {
			return invokeBrowser("dblclick", mergeTarget(opts))
		})
		_ = loc.Set("hover", func(opts goja.Value) *goja.Promise {
			return invokeBrowser("hover", mergeTarget(opts))
		})
		_ = loc.Set("fill", func(value string, opts goja.Value) *goja.Promise {
			m := mergeTarget(opts)
			m["text"] = value
			return invokeBrowser("fill", m)
		})
		_ = loc.Set("check", func(opts goja.Value) *goja.Promise {
			m := mergeTarget(opts)
			m["checked"] = true
			return invokeBrowser("check", m)
		})
		_ = loc.Set("uncheck", func(opts goja.Value) *goja.Promise {
			m := mergeTarget(opts)
			m["checked"] = false
			return invokeBrowser("check", m)
		})
		_ = loc.Set("selectOption", func(vals goja.Value, opts goja.Value) *goja.Promise {
			m := mergeTarget(opts)
			if s, ok := vals.Export().(string); ok {
				m["values"] = []string{s}
			} else if arr, ok := vals.Export().([]any); ok {
				list := make([]string, 0, len(arr))
				for _, item := range arr {
					list = append(list, fmt.Sprint(item))
				}
				m["values"] = list
			}
			return invokeBrowser("select", m)
		})
		_ = loc.Set("upload", func(paths goja.Value, opts goja.Value) *goja.Promise {
			m := mergeTarget(opts)
			if s, ok := paths.Export().(string); ok {
				m["paths"] = []string{s}
			} else if arr, ok := paths.Export().([]any); ok {
				list := make([]string, 0, len(arr))
				for _, item := range arr {
					list = append(list, fmt.Sprint(item))
				}
				m["paths"] = list
			}
			return invokeBrowser("upload", m)
		})
		_ = loc.Set("scroll", func(direction string, opts goja.Value) *goja.Promise {
			m := mergeTarget(opts)
			if direction != "" {
				m["direction"] = direction
			}
			return invokeBrowser("scroll", m)
		})
		_ = loc.Set("waitFor", func(opts goja.Value) *goja.Promise {
			m := toArgMap(opts)
			if sel, ok := base["selector"].(string); ok && sel != "" {
				m["for"] = "selector"
				m["value"] = sel
			} else if txt, ok := base["text"].(string); ok && txt != "" {
				m["for"] = "text"
				m["value"] = txt
			} else if name, ok := base["name"].(string); ok && name != "" {
				m["for"] = "text"
				m["value"] = name
			} else {
				m["for"] = "load"
			}
			return invokeBrowser("wait", m)
		})
		_ = loc.Set("textContent", func() *goja.Promise {
			if sel, ok := base["selector"].(string); ok && sel != "" {
				selJSON, _ := json.Marshal(sel)
				return invokeBrowser("eval", map[string]any{
					"expression": fmt.Sprintf("(function(){var el=document.querySelector(%s);return el?el.textContent:null;})()", string(selJSON)),
				})
			}
			if ref, ok := base["ref"].(string); ok && ref != "" {
				refJSON, _ := json.Marshal(ref)
				return invokeBrowser("eval", map[string]any{
					"expression": fmt.Sprintf("(function(){var el=window.__nexRefs&&window.__nexRefs.get(%s);return el?el.textContent:null;})()", string(refJSON)),
				})
			}
			return invokeBrowser("eval", map[string]any{"expression": "null"})
		})
		_ = loc.Set("count", func() *goja.Promise {
			if sel, ok := base["selector"].(string); ok && sel != "" {
				selJSON, _ := json.Marshal(sel)
				return invokeBrowser("eval", map[string]any{
					"expression": fmt.Sprintf("document.querySelectorAll(%s).length", string(selJSON)),
				})
			}
			return invokeBrowser("eval", map[string]any{"expression": "0"})
		})
		return loc
	}

	pageObj := vm.NewObject()
	_ = pageObj.Set("goto", func(url string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		m["url"] = url
		return invokeBrowser("open", m)
	})
	_ = pageObj.Set("snapshot", snapshotHelper)
	_ = pageObj.Set("evaluate", evalHelper)
	_ = pageObj.Set("locator", func(selectorOrRef string) *goja.Object {
		if isRefString(selectorOrRef) {
			return makeLocator(map[string]any{"ref": selectorOrRef})
		}
		return makeLocator(map[string]any{"selector": selectorOrRef})
	})
	_ = pageObj.Set("getByRole", func(role string, opts goja.Value) *goja.Object {
		base := map[string]any{"role": role}
		om := toArgMap(opts)
		if n, ok := om["name"].(string); ok && n != "" {
			base["name"] = n
		}
		return makeLocator(base)
	})
	_ = pageObj.Set("getByText", func(text string) *goja.Object {
		return makeLocator(map[string]any{"text": text})
	})
	_ = pageObj.Set("click", func(target goja.Value, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		applyTarget(m, target)
		return invokeBrowser("click", m)
	})
	_ = pageObj.Set("fill", func(target goja.Value, value string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		applyTarget(m, target)
		m["text"] = value
		return invokeBrowser("fill", m)
	})
	_ = pageObj.Set("press", func(key string) *goja.Promise {
		return invokeBrowser("press", map[string]any{"key": key})
	})
	_ = pageObj.Set("type", func(text string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		m["text"] = text
		return invokeBrowser("type", m)
	})
	_ = pageObj.Set("scroll", func(direction string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		if direction != "" {
			m["direction"] = direction
		}
		return invokeBrowser("scroll", m)
	})
	_ = pageObj.Set("waitForSelector", func(sel string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		m["for"] = "selector"
		m["value"] = sel
		return invokeBrowser("wait", m)
	})
	_ = pageObj.Set("waitForText", func(text string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		m["for"] = "text"
		m["value"] = text
		return invokeBrowser("wait", m)
	})
	_ = pageObj.Set("waitForURL", func(substr string, opts goja.Value) *goja.Promise {
		m := toArgMap(opts)
		m["for"] = "url"
		m["value"] = substr
		return invokeBrowser("wait", m)
	})
	_ = pageObj.Set("waitForTimeout", func(ms int) *goja.Promise {
		return invokeBrowser("wait", map[string]any{"for": "timeout", "timeout_ms": ms})
	})
	_ = pageObj.Set("screenshot", func(opts goja.Value) *goja.Promise {
		return invokeBrowser("screenshot", toArgMap(opts))
	})
	_ = pageObj.Set("console", func(opts goja.Value) *goja.Promise {
		return invokeBrowser("console", toArgMap(opts))
	})
	_ = pageObj.Set("network", func(opts goja.Value) *goja.Promise {
		return invokeBrowser("network", toArgMap(opts))
	})
	_ = pageObj.Set("downloads", func() *goja.Promise {
		return invokeBrowser("downloads", nil)
	})
	_ = pageObj.Set("cdp", func(method string, params goja.Value) *goja.Promise {
		m := map[string]any{"method": method}
		if p := toArgMap(params); len(p) > 0 {
			m["params"] = p
		}
		return invokeBrowser("cdp", m)
	})
	_ = pageObj.Set("tabs", func() *goja.Promise {
		return invokeBrowser("list_tabs", nil)
	})
	_ = pageObj.Set("newTab", func(url string) *goja.Promise {
		m := map[string]any{}
		if url != "" {
			m["url"] = url
		}
		return invokeBrowser("new_tab", m)
	})
	_ = pageObj.Set("switchTab", func(tabID string) *goja.Promise {
		return invokeBrowser("switch_tab", map[string]any{"tab_id": tabID})
	})
	_ = pageObj.Set("closeTab", func(tabID string) *goja.Promise {
		m := map[string]any{}
		if tabID != "" {
			m["tab_id"] = tabID
		}
		return invokeBrowser("close_tab", m)
	})
	_ = pageObj.Set("back", func() *goja.Promise { return invokeBrowser("back", nil) })
	_ = pageObj.Set("forward", func() *goja.Promise { return invokeBrowser("forward", nil) })
	_ = pageObj.Set("reload", func() *goja.Promise { return invokeBrowser("reload", nil) })
	_ = pageObj.Set("state", func() *goja.Promise { return invokeBrowser("get_state", nil) })
	_ = pageObj.Set("setViewport", func(width, height int) *goja.Promise {
		return invokeBrowser("set_viewport", map[string]any{"width": width, "height": height})
	})
	_ = pageObj.Set("handleDialog", func(accept bool, promptText string) *goja.Promise {
		m := map[string]any{"accept": accept}
		if promptText != "" {
			m["prompt_text"] = promptText
		}
		return invokeBrowser("handle_dialog", m)
	})
	_ = vm.Set("page", pageObj)

	_ = vm.Set("store", func(key string, val any) {
		if err := t.kv.Store(key, val); err != nil {
			panic(vm.ToValue(err.Error()))
		}
	})
	_ = vm.Set("load", func(key string) any {
		return t.kv.Load(key)
	})

	_ = vm.Set("searchTools", func(call goja.FunctionCall) goja.Value {
		p, resolve, _ := vm.NewPromise()
		var query, ns string
		limit := 20
		var rawOpts map[string]any
		if len(call.Arguments) >= 1 && call.Arguments[0] != nil && !goja.IsUndefined(call.Arguments[0]) && !goja.IsNull(call.Arguments[0]) {
			if obj, ok := call.Arguments[0].Export().(map[string]any); ok {
				query, _ = obj["query"].(string)
				rawOpts = obj
			} else {
				query = call.Arguments[0].String()
			}
		}
		if len(call.Arguments) >= 2 && call.Arguments[1] != nil && !goja.IsUndefined(call.Arguments[1]) && !goja.IsNull(call.Arguments[1]) {
			if optsMap, ok := call.Arguments[1].Export().(map[string]any); ok {
				rawOpts = optsMap
			}
		}
		if rawOpts != nil {
			ns, _ = rawOpts["namespace"].(string)
			if l, ok := rawOpts["limit"].(int64); ok {
				limit = int(l)
			} else if lf, ok := rawOpts["limit"].(float64); ok {
				limit = int(lf)
			}
		}
		pendingAsync++
		go func() {
			found := pool.SearchToolsCtx(execCtx, query, ns, t.workspacePath, limit)
			post(func() {
				pendingAsync--
				_ = resolve(found)
			})
		}()
		return vm.ToValue(p)
	})

	_ = vm.Set("describeTool", func(fullName string) *goja.Promise {
		p, resolve, reject := vm.NewPromise()
		pendingAsync++
		go func() {
			desc, err := pool.describeToolCtx(execCtx, fullName, t.workspacePath)
			post(func() {
				pendingAsync--
				if err != nil {
					_ = reject(vm.ToValue(err.Error()))
				} else {
					_ = resolve(desc)
				}
			})
		}()
		return p
	})

	// Helper that executes an MCP tool concurrently on a Go goroutine and resolves the Promise on the VM thread!
	invokeMCPAsync := func(namespace, toolName string, argVal goja.Value) *goja.Promise {
		promise, resolve, reject := vm.NewPromise()
		var rawCallArgs json.RawMessage = json.RawMessage(`{}`)
		if argVal != nil && !goja.IsUndefined(argVal) && !goja.IsNull(argVal) {
			if exported := argVal.Export(); exported != nil {
				if b, err := json.Marshal(exported); err == nil {
					rawCallArgs = b
				}
			}
		}

		fullName := namespace + "." + toolName

		pendingAsync++
		go func() {
			start := time.Now()
			if onUpdate != nil {
				onUpdate(fmt.Sprintf("[codemode -> %s started]\n", fullName))
			}

			if t.workspacePath != "" && !pool.IsNamespaceVisibleInWorkspace(namespace, t.workspacePath) {
				post(func() { pendingAsync--; _ = reject(vm.ToValue("MCP namespace unavailable in this workspace")) })
				return
			}
			if !pool.IsCodemodeExposure(namespace) {
				post(func() {
					pendingAsync--
					_ = reject(vm.ToValue("MCP namespace is not exposed via codemode (it uses direct or deferred exposure)"))
				})
				return
			}
			// Resolve permissions against the live local descriptor, even if discovery used cached metadata.
			readOnly := pool.liveReadOnly(execCtx, namespace, toolName)
			if t.authorizer != nil {
				if authErr := t.authorizer(execCtx, fullName, readOnly, rawCallArgs); authErr != nil {
					post(func() {
						pendingAsync--
						_ = reject(vm.ToValue(authErr.Error()))
					})
					return
				}
			}

			res, callErr := pool.Call(execCtx, namespace, toolName, rawCallArgs)
			if onUpdate != nil {
				onUpdate(fmt.Sprintf("[codemode -> %s finished in %dms]\n", fullName, time.Since(start).Milliseconds()))
			}

			post(func() {
				pendingAsync--
				if callErr != nil {
					_ = reject(vm.ToValue(callErr.Error()))
				} else {
					_ = resolve(res)
				}
			})
		}()

		return promise
	}

	_ = vm.Set("callTool", func(fullName string, args goja.Value) *goja.Promise {
		ns, tn, ok := strings.Cut(fullName, ".")
		if !ok {
			p, _, reject := vm.NewPromise()
			_ = reject(vm.ToValue("callTool expects '<namespace>.<tool>'"))
			return p
		}
		return invokeMCPAsync(ns, tn, args)
	})

	// Dynamic two-level `tools.<namespace>.<tool>(args)` proxy via goja.DynamicObject (< 1ms startup!)
	_ = vm.Set("tools", vm.NewDynamicObject(&rootToolsProxy{
		vm:     vm,
		invoke: invokeMCPAsync,
	}))

	wrappedScript := fmt.Sprintf("(async () => {\n%s\n})()", input.Code)
	val, err := vm.RunString(wrappedScript)
	if err != nil {
		return formatSandboxError(err, execCtx), nil
	}

	rootPromise, ok := val.Export().(*goja.Promise)
	if !ok {
		return tools.Result{Output: formatSandboxResult(val.Export(), textOutputs, opts.MaxOutputBytes), ExtraBlocks: extraBlocks}, nil
	}

	// Drive single-threaded JS microtask loop as concurrent Go MCP calls complete
	for rootPromise.State() == goja.PromiseStatePending && pendingAsync > 0 {
		select {
		case fn := <-vmTasks:
			fn()
		case <-execCtx.Done():
			return formatSandboxError(execCtx.Err(), execCtx), nil
		}
	}

	if rootPromise.State() == goja.PromiseStateRejected {
		rej := rootPromise.Result()
		msg := "codemode promise rejected"
		if rej != nil && !goja.IsUndefined(rej) && !goja.IsNull(rej) {
			msg = "codemode error: " + describeRejection(rej)
		}
		return tools.Result{Output: msg, IsError: true}, nil
	}

	var retVal any
	if rootPromise.State() == goja.PromiseStateFulfilled && rootPromise.Result() != nil && !goja.IsUndefined(rootPromise.Result()) {
		retVal = rootPromise.Result().Export()
	}

	return tools.Result{
		Output:      formatSandboxResult(retVal, textOutputs, opts.MaxOutputBytes),
		ExtraBlocks: extraBlocks,
	}, nil
}

type rootToolsProxy struct {
	vm     *goja.Runtime
	invoke func(ns, tool string, args goja.Value) *goja.Promise
}

func (r *rootToolsProxy) Get(ns string) goja.Value {
	return r.vm.NewDynamicObject(&nsToolsProxy{vm: r.vm, ns: ns, invoke: r.invoke})
}
func (r *rootToolsProxy) Set(string, goja.Value) bool { return false }
func (r *rootToolsProxy) Has(string) bool             { return true }
func (r *rootToolsProxy) Delete(string) bool          { return false }
func (r *rootToolsProxy) Keys() []string              { return nil }

type nsToolsProxy struct {
	vm     *goja.Runtime
	ns     string
	invoke func(ns, tool string, args goja.Value) *goja.Promise
}

func (n *nsToolsProxy) Get(toolName string) goja.Value {
	if toolName == "then" {
		return goja.Undefined()
	}
	return n.vm.ToValue(func(call goja.FunctionCall) goja.Value {
		var arg goja.Value
		if len(call.Arguments) > 0 {
			arg = call.Arguments[0]
		}
		return n.vm.ToValue(n.invoke(n.ns, toolName, arg))
	})
}
func (n *nsToolsProxy) Set(string, goja.Value) bool { return false }
func (n *nsToolsProxy) Has(string) bool             { return true }
func (n *nsToolsProxy) Delete(string) bool          { return false }
func (n *nsToolsProxy) Keys() []string              { return nil }

// describeRejection renders a rejected promise value for the model. A JS Error object
// exports to Go as an empty map (name/message/stack are non-enumerable), which used to
// surface as the useless "codemode error: map[]"; read those fields explicitly instead.
func describeRejection(rej goja.Value) string {
	if goja.IsUndefined(rej) || goja.IsNull(rej) {
		return "undefined"
	}
	if obj, ok := rej.(*goja.Object); ok {
		get := func(name string) string {
			v := obj.Get(name)
			if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
				return ""
			}
			s := v.String()
			if s == "undefined" || s == "null" {
				return ""
			}
			return s
		}
		name, message, stack := get("name"), get("message"), get("stack")
		if message != "" || name != "" {
			if name == "" || name == "Error" {
				name = "Error"
			}
			out := name + ": " + message
			if stack != "" && stack != message {
				if i := strings.Index(stack, "\n"); i >= 0 {
					// keep only the first stack frame line: enough to locate, small enough for context
					frames := strings.Split(stack[i+1:], "\n")
					for _, f := range frames {
						f = strings.TrimSpace(f)
						if f != "" {
							out += "\n" + f
							break
						}
					}
				}
			}
			return out
		}
		if s := obj.String(); s != "[object Object]" {
			return s
		}
	}
	b, err := json.Marshal(rej.Export())
	if err != nil {
		return fmt.Sprintf("%v", rej.Export())
	}
	return string(b)
}

func formatSandboxError(err error, execCtx context.Context) tools.Result {
	var intr *goja.InterruptedError
	if errors.As(err, &intr) || errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		return tools.Result{
			Output:  "codemode interrupted: execution timed out (possible infinite loop or slow MCP call)",
			IsError: true,
		}
	}
	return tools.Result{
		Output:  "codemode runtime error: " + err.Error(),
		IsError: true,
	}
}

func formatSandboxResult(retVal any, textOutputs []string, maxBytes int) string {
	var parts []string
	if len(textOutputs) > 0 {
		parts = append(parts, strings.Join(textOutputs, "\n"))
	}
	if retVal != nil {
		switch v := retVal.(type) {
		case string:
			parts = append(parts, v)
		default:
			b, err := json.MarshalIndent(v, "", "  ")
			if err == nil {
				parts = append(parts, string(b))
			}
		}
	}
	combined := strings.Join(parts, "\n")
	if combined == "" {
		return "(codemode finished with no output)"
	}
	if len(combined) > maxBytes {
		return combined[:maxBytes] + fmt.Sprintf("\n... [output truncated at %d bytes; filter/summarize further inside your codemode script]", maxBytes)
	}
	return combined
}
