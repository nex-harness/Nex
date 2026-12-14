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
	"strconv"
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

func command(agentID, cwd string) (*exec.Cmd, error) {
	var args []string
	switch agentID {
	case "grok":
		args = []string{"agent", "stdio"}
	case "agy":
		args = []string{"acp", "--process-per-session"}
	default:
		return nil, fmt.Errorf("unsupported ACP agent %q", agentID)
	}
	path, err := exec.LookPath(agentID)
	if err != nil {
		home, _ := os.UserHomeDir()
		for _, sub := range []string{".local/bin", ".grok/bin"} {
			if !filepath.IsAbs(home) {
				break
			}
			path, err = exec.LookPath(filepath.Join(home, sub, agentID))
			if err == nil {
				break
			}
		}
	}
	if err != nil || !filepath.IsAbs(path) {
		return nil, fmt.Errorf("ACP: install %s on this runner", agentID)
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = cwd
	for _, k := range []string{"HOME", "USER", "PATH", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL", "SYSTEMROOT", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "SSL_CERT_FILE", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "TERM=dumb")
	return cmd, nil
}

func Start(ctx context.Context, agentID, cwd string, handler Handler) (*Client, error) {
	cmd, err := command(agentID, cwd)
	if err != nil {
		return nil, err
	}
	c, err := launch(ctx, cmd, handler)
	if err != nil {
		return nil, err
	}
	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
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
