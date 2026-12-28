package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

func (c *Client) initialize(ctx context.Context) error {
	var res struct {
		ProtocolVersion int `json:"protocolVersion"`
		AgentInfo       struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"agentInfo"`
		AgentCapabilities struct {
			LoadSession        bool `json:"loadSession"`
			PromptCapabilities struct {
				Image bool `json:"image"`
				Audio bool `json:"audio"`
			} `json:"promptCapabilities"`
			MCPCapabilities struct {
				HTTP bool `json:"http"`
			} `json:"mcpCapabilities"`
			SessionCapabilities struct {
				Resume *struct{} `json:"resume"`
				Load   *struct{} `json:"load"`
				Fork   *struct{} `json:"fork"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
		AuthMethods []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
	}
	params := map[string]any{
		"protocolVersion": 1, "clientInfo": map[string]string{"name": "nex", "version": "1"},
		"clientCapabilities": map[string]any{},
	}
	if err := c.Call(ctx, "initialize", params, &res); err != nil {
		return err
	}
	if res.ProtocolVersion != 1 {
		return fmt.Errorf("ACP: unsupported protocol version %d", res.ProtocolVersion)
	}
	a := res.AgentCapabilities
	c.cap = ProbeResult{Name: res.AgentInfo.Name, Version: res.AgentInfo.Version, ProtocolVersion: 1,
		Image: a.PromptCapabilities.Image, Audio: a.PromptCapabilities.Audio, HTTP: a.MCPCapabilities.HTTP,
		Load: a.LoadSession || a.SessionCapabilities.Load != nil, Resume: a.SessionCapabilities.Resume != nil,
		Fork: a.SessionCapabilities.Fork != nil}
	for _, method := range res.AuthMethods {
		c.cap.AuthMethods = append(c.cap.AuthMethods, method.ID)
	}
	return nil
}

// DefaultLoginCommand returns the recommended CLI login command for a built-in ACP agent.
func DefaultLoginCommand(agentID string) string {
	switch agentID {
	case "grok":
		return "grok login"
	case "agy":
		return "agy login"
	case "claude":
		return "claude auth login"
	case "codex":
		return "codex login"
	default:
		return ""
	}
}

// DefaultInstallCommand returns the official installation command for a built-in ACP agent.
func DefaultInstallCommand(agentID string) string {
	switch agentID {
	case "grok":
		if runtime.GOOS == "windows" {
			return "irm https://x.ai/cli/install.ps1 | iex"
		}
		return "curl -fsSL https://x.ai/cli/install.sh | bash"
	case "agy":
		if runtime.GOOS == "windows" {
			return "irm https://antigravity.google/cli/install.ps1 | iex"
		}
		return "curl -fsSL https://antigravity.google/cli/install.sh | bash"
	case "claude":
		return "npm install -g @agentclientprotocol/claude-agent-acp"
	case "codex":
		return "npm install -g @agentclientprotocol/codex-acp"
	default:
		return ""
	}
}

// InstallAgent runs the official installer for a built-in ACP agent on the current Runner.
func InstallAgent(ctx context.Context, agentID, cwd string) (InstallResult, error) {
	installCmd := DefaultInstallCommand(agentID)
	if installCmd == "" {
		return InstallResult{
			Error: fmt.Sprintf("ACP: automatic installation is not available for %q", agentID),
		}, nil
	}

	var cmd *exec.Cmd
	switch agentID {
	case "grok", "agy":
		if runtime.GOOS == "windows" {
			ps, err := lookBinary("powershell")
			if err != nil {
				ps, err = lookBinary("pwsh")
			}
			if err != nil {
				return InstallResult{Command: installCmd, Error: "PowerShell not found on this runner"}, err
			}
			cmd = exec.CommandContext(ctx, ps, "-NoProfile", "-Command", installCmd)
		} else {
			bashBin, err := lookBinary("bash")
			if err != nil {
				bashBin, err = lookBinary("sh")
			}
			if err != nil {
				return InstallResult{Command: installCmd, Error: "bash/sh not found on this runner"}, err
			}
			cmd = exec.CommandContext(ctx, bashBin, "-lc", installCmd)
		}
	case "claude":
		npmBin, err := lookBinary("npm")
		if err != nil {
			return InstallResult{Command: installCmd, Error: "npm not found on this runner; please install Node.js first"}, err
		}
		cmd = exec.CommandContext(ctx, npmBin, "install", "-g", "@agentclientprotocol/claude-agent-acp")
	case "codex":
		npmBin, err := lookBinary("npm")
		if err != nil {
			return InstallResult{Command: installCmd, Error: "npm not found on this runner; please install Node.js first"}, err
		}
		cmd = exec.CommandContext(ctx, npmBin, "install", "-g", "@agentclientprotocol/codex-acp")
	}

	cmd.Dir = cwd
	for _, k := range []string{"HOME", "USER", "PATH", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL", "SYSTEMROOT", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "SSL_CERT_FILE", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "NPM_CONFIG_REGISTRY"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "TERM=dumb")

	rawOut, err := cmd.CombinedOutput()
	cleanOut := strings.TrimSpace(ansiRe.ReplaceAllString(string(rawOut), ""))
	if len(cleanOut) > 1500 {
		cleanOut = cleanOut[len(cleanOut)-1500:]
	}
	if err != nil {
		return InstallResult{
			Installed: false,
			Command:   installCmd,
			Output:    cleanOut,
			Error:     fmt.Sprintf("install failed: %v", err),
		}, err
	}
	return InstallResult{
		Installed: true,
		Command:   installCmd,
		Output:    cleanOut,
	}, nil
}

// Probe makes no model request. A new, empty session supplies the options
// offered to the currently signed-in account, including vendor-specific IDs.
func Probe(ctx context.Context, agentID, cwd string) (ProbeResult, error) {
	return ProbeWithCommand(ctx, agentID, "", cwd)
}

func ProbeWithCommand(ctx context.Context, agentID, customCmd, cwd string) (ProbeResult, error) {
	c, err := StartWithCommand(ctx, agentID, customCmd, cwd, nil)
	if err != nil {
		return ProbeResult{
			Installed:      false,
			LoginCommand:   DefaultLoginCommand(agentID),
			InstallCommand: DefaultInstallCommand(agentID),
		}, err
	}
	defer c.Close()
	res := c.Capabilities()
	res.Installed = true
	res.LoginCommand = DefaultLoginCommand(agentID)
	res.InstallCommand = DefaultInstallCommand(agentID)

	// Start best-effort account/plan identity lookup in parallel with session/new
	// so CLI checks (e.g. `agy login --status`) overlap with session startup.
	type identityResult struct {
		account string
		plan    string
	}
	idCh := make(chan identityResult, 1)
	go func() {
		acc, plan := probeAgentIdentity(ctx, agentID, customCmd, cwd)
		idCh <- identityResult{account: acc, plan: plan}
	}()

	var session struct {
		ConfigOptions []struct {
			ID           string `json:"id"`
			Category     string `json:"category"`
			CurrentValue string `json:"currentValue"`
			Options      []struct {
				Value       string `json:"value"`
				ID          string `json:"id"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"configOptions"`
		Models struct {
			AvailableModels []struct {
				ModelID string `json:"modelId"`
				ID      string `json:"id"`
				Name    string `json:"name"`
			} `json:"availableModels"`
		} `json:"models"`
		Modes *struct {
			CurrentModeID  string `json:"currentModeId"`
			AvailableModes []struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"availableModes"`
		} `json:"modes"`
		Meta json.RawMessage `json:"_meta"`
	}
	err = c.Call(ctx, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}}, &session)
	if err != nil {
		var rpcErr *rpcError
		if errors.As(err, &rpcErr) && rpcErr.Code == -32000 {
			res.Authenticated = false
		}
		return res, err
	}
	res.Authenticated = true
	if acc, plan := parseSessionMetaIdentity(session.Meta); acc != "" || plan != "" {
		if acc != "" {
			res.Account = acc
		}
		if plan != "" {
			res.Plan = plan
		}
	}
	// For Grok Build, query `_x.ai/billing` on the already-open ACP connection
	// to capture the subscription tier (e.g. "SuperGrok") at probe time.
	if agentID == "grok" && res.Plan == "" {
		billingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		var billingRaw json.RawMessage
		if c.Call(billingCtx, "_x.ai/billing", map[string]any{"includeAi": true}, &billingRaw) == nil {
			var payload struct {
				SubscriptionTier string `json:"subscription_tier"`
			}
			if json.Unmarshal(billingRaw, &payload) == nil {
				res.Plan = strings.TrimSpace(payload.SubscriptionTier)
			}
		}
		cancel()
	}
	select {
	case idRes := <-idCh:
		if res.Account == "" && idRes.account != "" {
			res.Account = idRes.account
		}
		if res.Plan == "" && idRes.plan != "" {
			res.Plan = idRes.plan
		}
	case <-time.After(4 * time.Second):
	case <-ctx.Done():
	}
	modeDescByID := map[string]string{}
	if session.Modes != nil {
		for _, m := range session.Modes.AvailableModes {
			if m.ID != "" && m.Description != "" {
				modeDescByID[m.ID] = m.Description
			}
		}
	}
	configModeFound := false
	for _, o := range session.ConfigOptions {
		opts := make([]Option, 0, len(o.Options))
		modeOpts := make([]ModeOption, 0, len(o.Options))
		for _, item := range o.Options {
			val := item.Value
			if val == "" {
				val = item.ID
			}
			if val == "" {
				continue
			}
			name := item.Name
			if name == "" {
				name = val
			}
			opts = append(opts, Option{Value: val, Name: item.Name})
			desc := item.Description
			if desc == "" {
				desc = modeDescByID[val]
			}
			modeOpts = append(modeOpts, ModeOption{ID: val, Name: name, Description: desc})
		}
		switch {
		case o.Category == "model" || o.ID == "model":
			res.Models = opts
		case o.Category == "thought_level" || o.ID == "reasoning_effort" || o.ID == "thought_level":
			res.Efforts = opts
		case o.Category == "mode" || o.ID == "mode" || o.ID == "permission_mode":
			res.Modes = modeOpts
			res.CurrentMode = o.CurrentValue
			configModeFound = true
		}
	}
	if !configModeFound && session.Modes != nil && len(session.Modes.AvailableModes) > 0 {
		for _, m := range session.Modes.AvailableModes {
			if m.ID == "" {
				continue
			}
			name := m.Name
			if name == "" {
				name = m.ID
			}
			res.Modes = append(res.Modes, ModeOption{ID: m.ID, Name: name, Description: m.Description})
		}
		res.CurrentMode = session.Modes.CurrentModeID
	}
	if res.CurrentMode == "" && len(res.Modes) > 0 {
		res.CurrentMode = res.Modes[0].ID
	}
	if len(res.Models) == 0 {
		for _, m := range session.Models.AvailableModels {
			val := m.ModelID
			if val == "" {
				val = m.ID
			}
			if val != "" {
				res.Models = append(res.Models, Option{Value: val, Name: m.Name})
			}
		}
	}
	augmentProbeModes(agentID, customCmd, &res)
	return res, nil
}

var (
	urlRe  = regexp.MustCompile(`https?://[^\s"'<>()]+`)
	codeRe = regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4,5}\b`)
)

// TriggerLogin starts the official CLI login flow for a built-in ACP agent on the Runner.
// When the CLI outputs a login URL (and optional device code) within a short window,
// it is captured and returned so the Web UI can immediately open or display it.
func TriggerLogin(ctx context.Context, agentID, cwd string) (LoginResult, error) {
	loginCmd := DefaultLoginCommand(agentID)
	var binName string
	var args []string
	switch agentID {
	case "grok":
		binName = "grok"
		args = []string{"login", "--device-auth"}
	case "agy":
		binName = "agy"
		args = []string{"login", "--no-browser"}
	case "claude":
		binName = "claude"
		args = []string{"auth", "login"}
	case "codex":
		binName = "codex"
		args = []string{"login", "--device-auth"}
	default:
		return LoginResult{Error: fmt.Sprintf("interactive login is not configured for %q; run the CLI login command on this runner", agentID)}, nil
	}

	path, err := lookBinary(binName)
	if err != nil {
		return LoginResult{Command: loginCmd, Error: err.Error()}, err
	}

	cmd := exec.Command(path, args...)
	cmd.Dir = cwd
	for _, k := range []string{"HOME", "USER", "PATH", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL", "SYSTEMROOT", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "SSL_CERT_FILE", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "DISPLAY", "WAYLAND_DISPLAY"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "BROWSER=echo")

	var buf bytes.Buffer
	pr, pw, err := os.Pipe()
	if err != nil {
		return LoginResult{Command: loginCmd, Error: err.Error()}, err
	}
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		return LoginResult{Command: loginCmd, Error: err.Error()}, err
	}
	pw.Close()

	// Read initial login prompt/URL for up to 5 seconds while letting the login
	// process continue running in the background so the user can finish OAuth/device-auth.
	type readResult struct {
		text string
	}
	ch := make(chan readResult, 1)
	go func() {
		tmp := make([]byte, 4096)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			_ = pr.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
			n, rErr := pr.Read(tmp)
			if n > 0 {
				buf.Write(tmp[:n])
				text := buf.String()
				if urlRe.FindString(text) != "" {
					// Give a brief moment for any device code printed on the next line.
					time.Sleep(350 * time.Millisecond)
					_ = pr.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
					if n2, _ := pr.Read(tmp); n2 > 0 {
						buf.Write(tmp[:n2])
					}
					break
				}
			}
			if rErr != nil && !errors.Is(rErr, os.ErrDeadlineExceeded) {
				break
			}
		}
		ch <- readResult{text: buf.String()}
		// Keep draining stdout/stderr until the background login process finishes.
		_ = pr.SetReadDeadline(time.Time{})
		_, _ = io.Copy(io.Discard, pr)
		_ = pr.Close()
		_ = cmd.Wait()
	}()

	var output string
	select {
	case r := <-ch:
		output = strings.TrimSpace(r.text)
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return LoginResult{Command: loginCmd, Error: ctx.Err().Error()}, ctx.Err()
	}

	// Clean up background login process after 5 minutes if user abandons login.
	go func(p *os.Process) {
		time.Sleep(5 * time.Minute)
		_ = p.Kill()
	}(cmd.Process)

	loginURL := strings.TrimRight(urlRe.FindString(output), ".,;)")
	code := codeRe.FindString(output)
	// Strip ANSI escape codes from message.
	cleanMsg := ansiRe.ReplaceAllString(output, "")
	if len(cleanMsg) > 500 {
		cleanMsg = cleanMsg[:500]
	}
	return LoginResult{
		Started: true,
		URL:     loginURL,
		Code:    code,
		Command: loginCmd,
		Message: strings.TrimSpace(cleanMsg),
	}, nil
}

var (
	ansiRe  = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
)

func parseSessionMetaIdentity(raw json.RawMessage) (account, plan string) {
	if len(raw) == 0 {
		return "", ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return "", ""
	}
	extractName := func(v any) string {
		switch x := v.(type) {
		case string:
			return strings.TrimSpace(x)
		case map[string]any:
			for _, k := range []string{"name", "displayName", "display_name", "label", "id"} {
				if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		return ""
	}
	extractAccount := func(v any) string {
		switch x := v.(type) {
		case string:
			return strings.TrimSpace(x)
		case map[string]any:
			for _, k := range []string{"email", "account", "username", "name"} {
				if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		return ""
	}
	// Antigravity advertises tier under `_meta.antigravity.tier`.
	if agy, ok := m["antigravity"].(map[string]any); ok {
		if tier, ok := agy["tier"]; ok {
			plan = extractName(tier)
		}
		if acc := extractAccount(agy["account"]); acc != "" {
			account = acc
		}
		if account == "" {
			if acc := extractAccount(agy["email"]); acc != "" {
				account = acc
			}
		}
	}
	if plan == "" {
		for _, k := range []string{"plan", "tier", "subscription_tier", "subscriptionTier", "subscription_type", "subscriptionType"} {
			if p := extractName(m[k]); p != "" {
				plan = p
				break
			}
		}
	}
	if account == "" {
		for _, k := range []string{"account", "email", "user"} {
			if a := extractAccount(m[k]); a != "" {
				account = a
				break
			}
		}
	}
	return account, plan
}

func resolveIdentityBinary(customCmd, defaultBin string, allowedCustomBases ...string) (string, bool) {
	if strings.TrimSpace(customCmd) == "" {
		p, err := lookBinary(defaultBin)
		return p, err == nil
	}
	argv, err := SplitCommand(customCmd)
	if err != nil || len(argv) == 0 {
		return "", false
	}
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(argv[0]), ".exe"))
	if base == strings.ToLower(defaultBin) {
		p, err := lookBinary(argv[0])
		return p, err == nil
	}
	for _, allowed := range allowedCustomBases {
		if base == strings.ToLower(allowed) {
			p, err := lookBinary(defaultBin)
			return p, err == nil
		}
	}
	return "", false
}

func runIdentityCLI(ctx context.Context, bin string, args []string, cwd string) string {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Dir = cwd
	for _, k := range []string{
		"HOME", "USER", "PATH", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL",
		"SYSTEMROOT", "USERPROFILE", "LOCALAPPDATA", "APPDATA",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR",
		"SSL_CERT_FILE", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY",
		"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "CODEX_API_KEY", "GEMINI_API_KEY",
	} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "TERM=dumb")
	rawOut, _ := cmd.CombinedOutput()
	return strings.TrimSpace(ansiRe.ReplaceAllString(string(rawOut), ""))
}

func probeAgentIdentity(ctx context.Context, agentID, customCmd, cwd string) (account, plan string) {
	switch agentID {
	case "agy":
		bin, ok := resolveIdentityBinary(customCmd, "agy")
		if !ok {
			return "", ""
		}
		out := runIdentityCLI(ctx, bin, []string{"login", "--status"}, cwd)
		return parseAgyLoginStatus(out), ""
	case "grok":
		if strings.TrimSpace(customCmd) != "" {
			if _, ok := resolveIdentityBinary(customCmd, "grok"); !ok {
				return "", ""
			}
		}
		return readGrokAuthEmail(), ""
	case "claude":
		bin, ok := resolveIdentityBinary(customCmd, "claude", "claude-agent-acp", "npx")
		if !ok {
			return "", ""
		}
		out := runIdentityCLI(ctx, bin, []string{"auth", "status", "--json"}, cwd)
		return parseClaudeAuthStatus(out)
	case "codex":
		bin, ok := resolveIdentityBinary(customCmd, "codex", "codex-acp", "npx")
		if !ok {
			return "", ""
		}
		out := runIdentityCLI(ctx, bin, []string{"login", "status"}, cwd)
		return parseCodexLoginStatus(out), ""
	default:
		return "", ""
	}
}

func parseAgyLoginStatus(raw string) string {
	clean := strings.TrimSpace(ansiRe.ReplaceAllString(raw, ""))
	if clean == "" {
		return ""
	}
	lower := strings.ToLower(clean)
	if strings.Contains(lower, "not signed in") || strings.Contains(lower, "not logged in") {
		return ""
	}
	for _, prefix := range []string{"signed in as ", "logged in as "} {
		if idx := strings.Index(lower, prefix); idx >= 0 {
			rest := strings.TrimSpace(clean[idx+len(prefix):])
			if nl := strings.IndexAny(rest, "\r\n"); nl >= 0 {
				rest = strings.TrimSpace(rest[:nl])
			}
			if paren := strings.Index(rest, " ("); paren >= 0 {
				rest = strings.TrimSpace(rest[:paren])
			}
			rest = strings.TrimRight(rest, ".,;:")
			if rest != "" {
				return rest
			}
		}
	}
	return strings.TrimSpace(emailRe.FindString(clean))
}

func readGrokAuthEmail() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(home, ".grok", "auth.json"))
	if err != nil || len(raw) == 0 {
		return ""
	}
	var entries map[string]struct {
		Email      string `json:"email"`
		CreateTime string `json:"create_time"`
		OIDCIssuer string `json:"oidc_issuer"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return ""
	}
	bestEmail := ""
	bestIsXAI := false
	bestTime := ""
	for k, entry := range entries {
		email := strings.TrimSpace(entry.Email)
		if email == "" {
			continue
		}
		isXAI := strings.Contains(strings.ToLower(entry.OIDCIssuer), "x.ai") ||
			strings.Contains(strings.ToLower(k), "x.ai")
		if bestEmail == "" || (isXAI && !bestIsXAI) || (isXAI == bestIsXAI && entry.CreateTime > bestTime) {
			bestEmail = email
			bestIsXAI = isXAI
			bestTime = entry.CreateTime
		}
	}
	return bestEmail
}

func parseClaudeAuthStatus(raw string) (account, plan string) {
	jsonBytes := extractJSONObject(raw)
	if len(jsonBytes) == 0 {
		return "", ""
	}
	var payload struct {
		LoggedIn          *bool  `json:"loggedIn"`
		Email             string `json:"email"`
		AccountEmail      string `json:"accountEmail"`
		OrgName           string `json:"orgName"`
		SubscriptionType  string `json:"subscriptionType"`
		SubscriptionType2 string `json:"subscription_type"`
		Plan              string `json:"plan"`
		Tier              string `json:"tier"`
	}
	if json.Unmarshal(jsonBytes, &payload) != nil {
		return "", ""
	}
	if payload.LoggedIn != nil && !*payload.LoggedIn {
		return "", ""
	}
	account = firstNonEmpty(payload.Email, payload.AccountEmail, payload.OrgName)
	rawPlan := firstNonEmpty(payload.SubscriptionType, payload.SubscriptionType2, payload.Plan, payload.Tier)
	if rawPlan != "" {
		plan = formatClaudePlanName(rawPlan)
	}
	return account, plan
}

func formatClaudePlanName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "free":
		return "Claude Free"
	case "pro":
		return "Claude Pro"
	case "max":
		return "Claude Max"
	case "team":
		return "Claude Team"
	case "enterprise":
		return "Claude Enterprise"
	default:
		return trimmed
	}
}

func parseCodexLoginStatus(raw string) string {
	clean := strings.TrimSpace(ansiRe.ReplaceAllString(raw, ""))
	if clean == "" {
		return ""
	}
	lower := strings.ToLower(clean)
	if strings.Contains(lower, "not logged in") || strings.Contains(lower, "not signed in") {
		return ""
	}
	if email := strings.TrimSpace(emailRe.FindString(clean)); email != "" {
		return email
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
