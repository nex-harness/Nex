package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxFrame = 16 << 20

type rpcFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	if e.Code == -32000 {
		return "ACP: sign in with the official CLI on this runner"
	}
	return fmt.Sprintf("ACP %d: %s", e.Code, e.Message)
}

type writeReq struct {
	data []byte
	done chan error
}

type Client struct {
	cmd      *exec.Cmd
	in       io.WriteCloser
	ctx      context.Context
	cancel   context.CancelFunc
	handler  Handler
	cap      ProbeResult
	mu       sync.Mutex
	next     int
	pending  map[string]chan rpcFrame
	write    chan writeReq
	finished chan struct{}
	stopped  chan struct{}
	failure  error
	once     sync.Once
}

// SplitCommand splits a command string into argv tokens respecting single/double quotes and backslash escapes.
func SplitCommand(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []string
	var cur strings.Builder
	var quote byte
	escaped := false
	inToken := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			inToken = true
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(raw) {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		switch c {
		case '\\':
			escaped = true
			inToken = true
		case '\'', '"':
			quote = c
			inToken = true
		case ' ', '\t', '\r', '\n':
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if escaped || quote != 0 {
		return nil, errors.New("ACP: invalid command syntax (unclosed quote or escape)")
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out, nil
}

func lookBinary(name string) (string, error) {
	if filepath.IsAbs(name) {
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			return name, nil
		}
		return "", fmt.Errorf("binary %q not found", name)
	}
	if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
		return path, nil
	}
	home, _ := os.UserHomeDir()
	searchDirs := []string{
		"/opt/homebrew/bin",
		"/usr/local/bin",
	}
	if filepath.IsAbs(home) {
		searchDirs = append([]string{
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".grok", "bin"),
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, "bin"),
		}, searchDirs...)
	}
	for _, dir := range searchDirs {
		if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil && filepath.IsAbs(path) {
			return path, nil
		}
	}
	return "", fmt.Errorf("ACP: install %s on this runner", name)
}

func defaultCommand(agentID string) (string, []string, error) {
	switch agentID {
	case "grok":
		p, err := lookBinary("grok")
		return p, []string{"agent", "stdio"}, err
	case "agy":
		p, err := lookBinary("agy")
		return p, []string{"acp", "--process-per-session"}, err
	case "claude":
		if p, err := lookBinary("claude-agent-acp"); err == nil {
			return p, nil, nil
		}
		if npx, err := lookBinary("npx"); err == nil {
			return npx, []string{"-y", "@agentclientprotocol/claude-agent-acp"}, nil
		}
		return "", nil, errors.New("ACP: install claude-agent-acp (or Node.js/npx) on this runner")
	case "codex":
		if p, err := lookBinary("codex-acp"); err == nil {
			return p, nil, nil
		}
		if npx, err := lookBinary("npx"); err == nil {
			return npx, []string{"-y", "@agentclientprotocol/codex-acp"}, nil
		}
		return "", nil, errors.New("ACP: install codex-acp (or Node.js/npx) on this runner")
	default:
		return "", nil, fmt.Errorf("ACP: custom agent %q requires a startup command", agentID)
	}
}

func commandWithCustom(agentID, customCmd, cwd string) (*exec.Cmd, error) {
	return commandWithCustomAndEnv(agentID, customCmd, cwd, nil)
}

func commandWithCustomAndEnv(agentID, customCmd, cwd string, extraEnv map[string]string) (*exec.Cmd, error) {
	var bin string
	var args []string
	var err error
	if strings.TrimSpace(customCmd) != "" {
		argv, parseErr := SplitCommand(customCmd)
		if parseErr != nil {
			return nil, parseErr
		}
		if len(argv) == 0 {
			return nil, errors.New("ACP: startup command is empty")
		}
		bin, err = lookBinary(argv[0])
		if err != nil {
			return nil, err
		}
		args = argv[1:]
	} else {
		bin, args, err = defaultCommand(agentID)
		if err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = cwd
	envMap := make(map[string]string, 32+len(extraEnv))
	for _, k := range []string{"HOME", "USER", "PATH", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL", "SYSTEMROOT", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "SSL_CERT_FILE", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "CODEX_API_KEY", "GEMINI_API_KEY", "CLAUDE_CODE_EXECUTABLE", "CODEX_PATH"} {
		if v, ok := os.LookupEnv(k); ok {
			envMap[k] = v
		}
	}
	for k, v := range extraEnv {
		if k == "" || strings.ContainsAny(k, "=\x00") || k == "TERM" || k == "AGY_CLI_DISABLE_AUTO_UPDATE" {
			continue
		}
		envMap[k] = v
	}
	envMap["AGY_CLI_DISABLE_AUTO_UPDATE"] = "true"
	envMap["TERM"] = "dumb"
	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		cmd.Env = append(cmd.Env, k+"="+envMap[k])
	}
	return cmd, nil
}

func command(agentID, cwd string) (*exec.Cmd, error) {
	return commandWithCustom(agentID, "", cwd)
}

func Start(ctx context.Context, agentID, cwd string, handler Handler) (*Client, error) {
	return StartWithCommand(ctx, agentID, "", cwd, handler)
}

func StartWithCommand(ctx context.Context, agentID, customCmd, cwd string, handler Handler) (*Client, error) {
	return StartWithOptions(ctx, agentID, customCmd, cwd, nil, handler)
}

func StartWithOptions(ctx context.Context, agentID, customCmd, cwd string, extraEnv map[string]string, handler Handler) (*Client, error) {
	cmd, err := commandWithCustomAndEnv(agentID, customCmd, cwd, extraEnv)
	if err != nil {
		return nil, err
	}
	c, err := launch(ctx, cmd, handler)
	if err != nil {
		return nil, err
	}
	timeout := 20 * time.Second
	if strings.Contains(filepath.Base(cmd.Path), "npx") {
		// npx cold download on first launch can take slightly longer.
		timeout = 45 * time.Second
	}
	initCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err = c.initialize(initCtx); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func launch(ctx context.Context, cmd *exec.Cmd, h Handler) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	// The caller owns Close. Keep stdin available to deliver session/cancel
	// even after the foreground prompt has been interrupted.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	c := &Client{ctx: ctx, cancel: cancel, cmd: cmd, in: in, handler: h, pending: make(map[string]chan rpcFrame), write: make(chan writeReq), finished: make(chan struct{}), stopped: make(chan struct{})}
	go func() {
		defer close(c.stopped)
		defer cancel()
		defer in.Close()
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 64*1024), maxFrame)
		for scanner.Scan() {
			var frame rpcFrame
			if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil || frame.JSONRPC != "2.0" {
				c.fail(errors.New("ACP: invalid JSON-RPC response"))
				break
			}
			if frame.Method != "" {
				if len(frame.ID) > 0 {
					go c.respond(frame)
				} else if h != nil {
					_, _ = h(ctx, frame.Method, frame.Params)
				}
				continue
			}
			c.mu.Lock()
			ch := c.pending[string(frame.ID)]
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- frame:
				default:
				}
			}
		}
		if err := scanner.Err(); err != nil {
			c.fail(fmt.Errorf("ACP read: %w", err))
		} else {
			c.fail(errors.New("ACP: agent connection closed"))
		}
		out.Close()
		cancel()
		_ = cmd.Wait()
	}()
	go func() {
		defer close(c.finished)
		for {
			select {
			case <-ctx.Done():
				return
			case req := <-c.write:
				_, err := in.Write(req.data)
				req.done <- err
				if err != nil {
					c.fail(err)
					cancel()
					return
				}
			}
		}
	}()
	return c, nil
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure == nil {
		c.failure = err
	}
}
func (c *Client) connectionError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != nil {
		return c.failure
	}
	return c.ctx.Err()
}

func (c *Client) send(ctx context.Context, f rpcFrame) error {
	f.JSONRPC = "2.0"
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if len(b) > maxFrame {
		return errors.New("ACP: request exceeds frame limit")
	}
	req := writeReq{data: append(b, '\n'), done: make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return c.connectionError()
	case c.write <- req:
	}
	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return c.connectionError()
	}
}

func (c *Client) respond(f rpcFrame) {
	response := rpcFrame{ID: f.ID}
	var value any
	var err error
	if c.handler != nil {
		value, err = c.handler(c.ctx, f.Method, f.Params)
	}
	if c.handler == nil || err != nil {
		response.Error = &rpcError{-32601, "unsupported agent request"}
	} else {
		response.Result, err = json.Marshal(value)
		if err != nil {
			response.Error = &rpcError{-32603, "invalid client response"}
		}
	}
	_ = c.send(c.ctx, response)
}

func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.next++
	id := strconv.Itoa(c.next)
	ch := make(chan rpcFrame, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	if err = c.send(ctx, rpcFrame{ID: json.RawMessage(id), Method: method, Params: data}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return c.connectionError()
	case f := <-ch:
		if f.Error != nil {
			return f.Error
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(f.Result, result)
	}
}

func (c *Client) Notify(method string, params any) error {
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return c.send(ctx, rpcFrame{Method: method, Params: b})
}
func (c *Client) Capabilities() ProbeResult { return c.cap }
func (c *Client) Close() error {
	c.once.Do(func() {
		c.cancel()
		_ = c.in.Close()
		select {
		case <-c.stopped:
		case <-time.After(time.Second):
			_ = c.cmd.Process.Kill()
			<-c.stopped
		}
		<-c.finished
	})
	return nil
}
