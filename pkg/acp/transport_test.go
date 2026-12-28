package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const helperWait = 10 * time.Second

// helperCommand re-executes this test binary as a fake ACP CLI speaking
// newline-delimited JSON-RPC on stdin/stdout.
func helperCommand(t *testing.T, mode string, extra ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHelperProcess$", "-test.paniconexit0=false")
	cmd.Env = append(os.Environ(), append([]string{"ACP_HELPER_MODE=" + mode}, extra...)...)
	return cmd
}

func launchHelper(t *testing.T, mode string, h Handler, extra ...string) *Client {
	t.Helper()
	c, err := launch(context.Background(), helperCommand(t, mode, extra...), h)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// TestHelperProcess is the fake CLI. It is a no-op unless ACP_HELPER_MODE is
// set, so it passes when the real suite runs it.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("ACP_HELPER_MODE")
	if mode == "" {
		return
	}
	defer os.Exit(0)

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64*1024), maxFrame)
	out := bufio.NewWriter(os.Stdout)
	emit := func(f rpcFrame) {
		f.JSONRPC = "2.0"
		b, err := json.Marshal(f)
		if err != nil {
			return
		}
		out.Write(b)
		out.WriteByte('\n')
		out.Flush()
	}
	next := func() (rpcFrame, bool) {
		for in.Scan() {
			var f rpcFrame
			if json.Unmarshal(in.Bytes(), &f) == nil {
				return f, true
			}
		}
		return rpcFrame{}, false
	}

	switch mode {
	case "reverse":
		// Collect every request, then answer them in reverse order.
		n, _ := strconv.Atoi(os.Getenv("ACP_HELPER_N"))
		var reqs []rpcFrame
		for len(reqs) < n {
			f, ok := next()
			if !ok {
				return
			}
			reqs = append(reqs, f)
		}
		for i := len(reqs) - 1; i >= 0; i-- {
			emit(rpcFrame{ID: reqs[i].ID, Result: reqs[i].Params})
		}
	case "events":
		// One notification plus one agent->client request carrying a string id.
		req, ok := next()
		if !ok {
			return
		}
		emit(rpcFrame{Method: "session/update", Params: json.RawMessage(`{"n":1}`)})
		emit(rpcFrame{ID: json.RawMessage(`"agent-1"`), Method: "fs/read", Params: json.RawMessage(`{"path":"/tmp"}`)})
		resp, ok := next()
		if !ok {
			return
		}
		if resp.Error != nil || string(resp.ID) != `"agent-1"` {
			emit(rpcFrame{ID: req.ID, Error: &rpcError{Code: -32000, Message: "unexpected reverse response id " + string(resp.ID)}})
			return
		}
		emit(rpcFrame{ID: req.ID, Result: json.RawMessage(`{"ok":true}`)})
	case "probe":
		for {
			req, ok := next()
			if !ok {
				return
			}
			switch req.Method {
			case "initialize":
				emit(rpcFrame{ID: req.ID, Result: json.RawMessage(`{"protocolVersion":1,"agentInfo":{"name":"Fake","version":"1.2.3"},"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true},"mcpCapabilities":{"http":true},"sessionCapabilities":{"resume":{},"fork":{}}}}`)})
			case "session/new":
				emit(rpcFrame{ID: req.ID, Result: json.RawMessage(`{"sessionId":"s1","modes":{"currentModeId":"default","availableModes":[{"id":"default","name":"Default","description":"Ask first"},{"id":"plan","name":"Plan","description":"Plan only"}]},"configOptions":[{"id":"model","category":"model","type":"select","currentValue":"m1","options":[{"value":"m1","name":"M1"}]},{"id":"mode","category":"mode","type":"select","currentValue":"default","options":[{"value":"default","name":"Default","description":"Ask first"},{"value":"accept-edits","name":"Accept edits","description":"Auto accept edits"},{"value":"plan","name":"Plan"}]}],"_meta":{"antigravity":{"tier":{"name":"Google AI Ultra","id":"g1-ultra-tier"}}}}`)})
			default:
				emit(rpcFrame{ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found"}})
			}
		}
	case "billing":
		for {
			req, ok := next()
			if !ok {
				return
			}
			switch req.Method {
			case "initialize":
				emit(rpcFrame{ID: req.ID, Result: json.RawMessage(`{"protocolVersion":1,"agentInfo":{"name":"Grok Build","version":"1.0.112"},"agentCapabilities":{}}`)})
			case "session/new":
				emit(rpcFrame{ID: req.ID, Result: json.RawMessage(`{"sessionId":"s-grok","configOptions":[{"id":"model","category":"model","type":"select","currentValue":"grok-4.7","options":[{"value":"grok-4.7","name":"Grok 4.7"}]}]}`)})
			case "_x.ai/billing":
				emit(rpcFrame{ID: req.ID, Result: json.RawMessage(`{"config":{"creditUsagePercent":3.0,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","start":"2026-12-11T14:19:07.122521+00:00","end":"2099-12-18T14:19:07.122521+00:00"},"onDemandCap":{"val":0},"onDemandUsed":{"val":0},"prepaidBalance":{"val":0},"isUnifiedBillingUser":true},"subscription_tier":"SuperGrok"}`)})
			default:
				emit(rpcFrame{ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found"}})
			}
		}
	case "garbage":
		if _, ok := next(); !ok {
			return
		}
		out.WriteString("{not json\n")
		out.Flush()
	case "hang":
		if _, ok := next(); !ok {
			return
		}
		emit(rpcFrame{Method: "helper/ready"})
	case "eof":
		if _, ok := next(); !ok {
			return
		}
		return
	}
	// Stay alive until the client closes stdin so replies never race teardown.
	for in.Scan() {
	}
}

func TestCallPairsResponsesOutOfOrder(t *testing.T) {
	const n = 8
	c := launchHelper(t, "reverse", nil, "ACP_HELPER_N="+strconv.Itoa(n))

	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), helperWait)
			defer cancel()
			var got struct {
				N int `json:"n"`
			}
			if err := c.Call(ctx, "test/echo", map[string]int{"n": i}, &got); err != nil {
				errs[i] = err
				return
			}
			if got.N != i {
				errs[i] = fmt.Errorf("response for %d delivered to caller %d", got.N, i)
			}
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("call %d: %v", i, err)
		}
	}
}

func TestNotificationAndReverseRequest(t *testing.T) {
	notes := make(chan string, 1)
	reverse := make(chan string, 1)
	h := func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "session/update":
			notes <- string(params)
			return nil, nil
		case "fs/read":
			reverse <- string(params)
			return map[string]string{"content": "ok"}, nil
		}
		return nil, fmt.Errorf("unexpected method %q", method)
	}
	c := launchHelper(t, "events", h)

	ctx, cancel := context.WithTimeout(context.Background(), helperWait)
	defer cancel()
	var res struct {
		OK bool `json:"ok"`
	}
	if err := c.Call(ctx, "test/start", struct{}{}, &res); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !res.OK {
		t.Fatal("fake CLI did not accept the reverse response")
	}
	select {
	case p := <-notes:
		if p != `{"n":1}` {
			t.Errorf("notification params = %s", p)
		}
	case <-time.After(helperWait):
		t.Fatal("notification never reached the handler")
	}
	select {
	case p := <-reverse:
		if p != `{"path":"/tmp"}` {
			t.Errorf("reverse request params = %s", p)
		}
	case <-time.After(helperWait):
		t.Fatal("agent request never reached the handler")
	}
}

func TestInvalidFrameFailsPendingCall(t *testing.T) {
	c := launchHelper(t, "garbage", nil)
	ctx, cancel := context.WithTimeout(context.Background(), helperWait)
	defer cancel()
	var res json.RawMessage
	err := c.Call(ctx, "test/echo", struct{}{}, &res)
	if err == nil || !strings.Contains(err.Error(), "invalid JSON-RPC response") {
		t.Fatalf("err = %v, want invalid JSON-RPC response", err)
	}
}

func TestClosedConnectionFailsPendingCall(t *testing.T) {
	c := launchHelper(t, "eof", nil)
	ctx, cancel := context.WithTimeout(context.Background(), helperWait)
	defer cancel()
	var res json.RawMessage
	err := c.Call(ctx, "test/echo", struct{}{}, &res)
	if err == nil || !strings.Contains(err.Error(), "agent connection closed") {
		t.Fatalf("err = %v, want agent connection closed", err)
	}
}

func TestCloseWakesPendingCall(t *testing.T) {
	ready := make(chan struct{}, 1)
	h := func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "helper/ready" {
			ready <- struct{}{}
		}
		return nil, nil
	}
	c := launchHelper(t, "hang", h)

	done := make(chan error, 1)
	go func() { done <- c.Call(context.Background(), "test/hang", struct{}{}, nil) }()

	select {
	case <-ready:
	case <-time.After(helperWait):
		t.Fatal("fake CLI never received the request")
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("pending Call returned nil after Close")
		}
	case <-time.After(helperWait):
		t.Fatal("Close did not wake the pending Call")
	}
}

func TestProbeWithCommandParsesModes(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "fake-acp-probe")
	body := fmt.Sprintf("#!/bin/sh\nexport ACP_HELPER_MODE=probe\nexec %q -test.run=^TestHelperProcess$ -test.paniconexit0=false\n", exe)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := ProbeWithCommand(context.Background(), "custom-agent", script, t.TempDir())
	if err != nil {
		t.Fatalf("ProbeWithCommand: %v", err)
	}
	if !res.Installed || !res.Authenticated || res.Version != "1.2.3" || !res.Resume || !res.Load || !res.Fork {
		t.Fatalf("unexpected probe result: %+v", res)
	}
	if len(res.Models) != 1 || res.Models[0].Value != "m1" {
		t.Fatalf("unexpected models: %+v", res.Models)
	}
	if res.CurrentMode != "default" {
		t.Fatalf("current mode = %q, want default", res.CurrentMode)
	}
	if len(res.Modes) != 3 {
		t.Fatalf("expected 3 modes, got %+v", res.Modes)
	}
	if res.Modes[1].ID != "accept-edits" || res.Modes[1].Name != "Accept edits" || res.Modes[1].Description != "Auto accept edits" {
		t.Fatalf("unexpected mode option: %+v", res.Modes[1])
	}
	if res.Plan != "Google AI Ultra" {
		t.Fatalf("plan = %q, want Google AI Ultra", res.Plan)
	}
}

func TestProbeGrokReadsBillingPlanAndAuthEmail(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	grokDir := filepath.Join(home, ".grok")
	if err := os.MkdirAll(grokDir, 0o755); err != nil {
		t.Fatal(err)
	}
	authJSON := `{"cursor::session":{"email":null,"create_time":"2026-12-15T10:00:00Z","oidc_issuer":"https://cursor.com"},"https://auth.x.ai::abc":{"email":"alice@example.com","create_time":"2026-12-21T15:00:00Z","oidc_issuer":"https://auth.x.ai"}}`
	if err := os.WriteFile(filepath.Join(grokDir, "auth.json"), []byte(authJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readGrokAuthEmail(); got != "alice@example.com" {
		t.Fatalf("readGrokAuthEmail = %q, want alice@example.com", got)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "grok")
	body := fmt.Sprintf("#!/bin/sh\nexport ACP_HELPER_MODE=billing\nexec %q -test.run=^TestHelperProcess$ -test.paniconexit0=false\n", exe)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := ProbeWithCommand(context.Background(), "grok", script, t.TempDir())
	if err != nil {
		t.Fatalf("ProbeWithCommand grok: %v", err)
	}
	if res.Plan != "SuperGrok" {
		t.Fatalf("grok plan = %q, want SuperGrok", res.Plan)
	}
	if res.Account != "alice@example.com" {
		t.Fatalf("grok account = %q, want alice@example.com", res.Account)
	}
}

func TestParseAgentIdentityHelpers(t *testing.T) {
	if got := parseAgyLoginStatus("Signed in as user@example.com (Google OAuth)."); got != "user@example.com" {
		t.Fatalf("parseAgyLoginStatus = %q, want user@example.com", got)
	}
	if got := parseAgyLoginStatus("Not signed in."); got != "" {
		t.Fatalf("parseAgyLoginStatus not signed in = %q, want empty", got)
	}

	acc, plan := parseClaudeAuthStatus(`{"loggedIn":true,"email":"dev@anthropic.example","subscriptionType":"max"}`)
	if acc != "dev@anthropic.example" || plan != "Claude Max" {
		t.Fatalf("parseClaudeAuthStatus = (%q, %q), want (dev@anthropic.example, Claude Max)", acc, plan)
	}
	acc2, plan2 := parseClaudeAuthStatus(`{"loggedIn":false,"email":"old@example.com","subscriptionType":"pro"}`)
	if acc2 != "" || plan2 != "" {
		t.Fatalf("loggedOut claude should return empty, got (%q, %q)", acc2, plan2)
	}
}

func TestCommandRejectsUnknownAgent(t *testing.T) {
	cmd, err := command("unknown-agent", t.TempDir())
	if cmd != nil || err == nil || !strings.Contains(err.Error(), "requires a startup command") {
		t.Fatalf("got (%v, %v), want custom agent startup command error", cmd, err)
	}
}

func TestSplitCommandAndCustomCommand(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "my-acp")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	cmd, err := commandWithCustom("my-agent", `my-acp --mode "stdio v1" --flag`, dir)
	if err != nil {
		t.Fatalf("commandWithCustom: %v", err)
	}
	if filepath.Base(cmd.Path) != "my-acp" || len(cmd.Args) != 4 || cmd.Args[2] != "stdio v1" {
		t.Fatalf("unexpected custom argv: %#v", cmd.Args)
	}
	if _, err := SplitCommand(`my-acp "unclosed`); err == nil {
		t.Fatal("expected error for unclosed quote")
	}
}

func TestCommandRequiresInstalledCLI(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	cmd, err := command("grok", t.TempDir())
	if cmd != nil || err == nil || !strings.Contains(err.Error(), "install grok") {
		t.Fatalf("got (%v, %v), want install grok", cmd, err)
	}
}

func TestCommandEnvIsAllowlisted(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "agy")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("ACP_TEST_SECRET", "s3cret")

	cmd, err := command("agy", dir)
	if err != nil {
		t.Fatalf("command: %v", err)
	}
	if cmd.Process != nil {
		t.Fatal("command() must not start the CLI")
	}
	if !filepath.IsAbs(cmd.Path) || filepath.Base(cmd.Path) != "agy" {
		t.Fatalf("path = %q, want absolute path to agy", cmd.Path)
	}
	if cmd.Dir != dir {
		t.Errorf("Dir = %q, want %q", cmd.Dir, dir)
	}
	if got := strings.Join(cmd.Args[1:], " "); got != "acp --process-per-session" {
		t.Errorf("args = %q", got)
	}

	allowed := map[string]bool{
		"HOME": true, "USER": true, "PATH": true, "TMPDIR": true, "TEMP": true, "TMP": true,
		"LANG": true, "LC_ALL": true, "SYSTEMROOT": true, "USERPROFILE": true, "LOCALAPPDATA": true,
		"APPDATA": true, "XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true, "XDG_RUNTIME_DIR": true,
		"SSL_CERT_FILE": true, "HTTPS_PROXY": true, "HTTP_PROXY": true, "NO_PROXY": true,
		"AGY_CLI_DISABLE_AUTO_UPDATE": true, "TERM": true,
	}
	seen := map[string]string{}
	for _, kv := range cmd.Env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed env entry %q", kv)
		}
		if !allowed[k] {
			t.Errorf("untrusted env leaked: %q", k)
		}
		seen[k] = v
	}
	if _, ok := seen["ACP_TEST_SECRET"]; ok {
		t.Error("secret env was injected into the CLI")
	}
	if seen["HOME"] != dir {
		t.Errorf("HOME = %q, want %q", seen["HOME"], dir)
	}
	if seen["AGY_CLI_DISABLE_AUTO_UPDATE"] != "true" || seen["TERM"] != "dumb" {
		t.Errorf("fixed env = %v", seen)
	}
}

func TestCommandWithCustomAndEnvOverlaysExtraEnv(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "agy")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)

	cmd, err := commandWithCustomAndEnv("agy", "", dir, map[string]string{
		"GITHUB_TOKEN":                "ghp_example123",
		"TERM":                        "xterm-256color",
		"AGY_CLI_DISABLE_AUTO_UPDATE": "false",
		"BAD=KEY":                     "ignored",
	})
	if err != nil {
		t.Fatalf("commandWithCustomAndEnv: %v", err)
	}
	seen := map[string]string{}
	for _, kv := range cmd.Env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed env entry %q", kv)
		}
		seen[k] = v
	}
	if seen["GITHUB_TOKEN"] != "ghp_example123" {
		t.Fatalf("GITHUB_TOKEN = %q, want ghp_example123", seen["GITHUB_TOKEN"])
	}
	if seen["TERM"] != "dumb" || seen["AGY_CLI_DISABLE_AUTO_UPDATE"] != "true" {
		t.Fatalf("protected transport env vars must not be overridden: TERM=%q AGY=%q", seen["TERM"], seen["AGY_CLI_DISABLE_AUTO_UPDATE"])
	}
	if _, ok := seen["BAD=KEY"]; ok {
		t.Fatal("invalid env key must be ignored")
	}
}
