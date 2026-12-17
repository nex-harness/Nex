package acp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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
		Load: a.LoadSession || a.SessionCapabilities.Load != nil, Resume: a.SessionCapabilities.Resume != nil}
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

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
