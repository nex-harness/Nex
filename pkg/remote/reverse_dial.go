package remote

import (
	"bufio"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

const (
	// DefaultReverseListenPort is the default TCP port a Runner listens on in server_to_runner mode.
	DefaultReverseListenPort = 18090

	// ReverseYamuxStreamWindow is the per-stream flow-control window (4 MiB) tuned for high-FPS
	// Browser Use screencasts (0x10), MJPEG remote desktop fallback (0x11), and binary transfers.
	ReverseYamuxStreamWindow = 4 * 1024 * 1024

	reverseHandshakeVersion = 1
	reverseHandshakeMaxLine = 8192
)

// reverseYamuxConfig returns a yamux configuration tuned for Server -> Runner reverse-dial tunnels.
func reverseYamuxConfig() *yamux.Config {
	cfg := yamuxConfig()
	cfg.MaxStreamWindowSize = ReverseYamuxStreamWindow
	cfg.KeepAliveInterval = 30 * time.Second
	cfg.ConnectionWriteTimeout = 60 * time.Second
	return cfg
}

type reverseHandshakeReq struct {
	Version      int    `json:"v"`
	Token        string `json:"token,omitempty"`
	ServerNodeID string `json:"server_node_id,omitempty"`
	ServerFP     string `json:"server_fp,omitempty"`
}

type reverseHandshakeResp struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	RunnerID string `json:"runner_id,omitempty"`
	RunnerFP string `json:"runner_fp,omitempty"`
}

// ReverseTunnelMeta captures verified peer metadata from a reverse-dial handshake.
type ReverseTunnelMeta struct {
	RunnerID string
	RunnerFP string
	ServerFP string
}

// ReverseListenerTLSConfig builds the Runner's TLS 1.3 server config for Server -> Runner connections.
// If expectedServerFP is non-empty, strict Ed25519 client certificate pinning is enforced at TLS handshake.
// Otherwise, any valid Ed25519 client certificate is accepted and authentication is enforced by the
// subsequent pre-yamux token handshake.
func ReverseListenerTLSConfig(runnerID *Identity, expectedServerFP string) *tls.Config {
	want := strings.ToLower(strings.TrimSpace(expectedServerFP))
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{runnerID.TLSCert},
		ClientAuth:   tls.RequireAnyClientCert,
		NextProtos:   []string{"nex-reverse-dial/1"},
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("remote: server client certificate required")
			}
			got, err := FingerprintFromCert(rawCerts[0])
			if err != nil {
				return err
			}
			if want != "" {
				if len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
					return fmt.Errorf("remote: server fingerprint mismatch (got=%s want=%s)", ShortFingerprint(got), ShortFingerprint(want))
				}
			}
			return nil
		},
	}
}

// ReverseDialClientTLSConfig builds the Server's TLS 1.3 client config when dialing a Runner listener.
// If expectedRunnerFP is non-empty, strict Ed25519 server certificate pinning is enforced; otherwise the
// Runner's Ed25519 certificate is still parsed and validated as Ed25519 so the caller can TOFU-pin its FP.
func ReverseDialClientTLSConfig(serverID *Identity, expectedRunnerFP string) *tls.Config {
	want := strings.ToLower(strings.TrimSpace(expectedRunnerFP))
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{serverID.TLSCert},
		InsecureSkipVerify: true, // Verified via Ed25519 public-key fingerprint pinning below
		NextProtos:         []string{"nex-reverse-dial/1"},
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("remote: runner certificate required")
			}
			got, err := FingerprintFromCert(rawCerts[0])
			if err != nil {
				return err
			}
			if want != "" {
				if len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
					return fmt.Errorf("remote: runner fingerprint mismatch (got=%s want=%s)", ShortFingerprint(got), ShortFingerprint(want))
				}
			}
			return nil
		},
	}
}

// prefixedConn replays bytes already buffered by a bufio.Reader before reading directly from the underlying Conn.
type prefixedConn struct {
	net.Conn
	r io.Reader
}

func (c *prefixedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func wrapBufferedConn(conn net.Conn, br *bufio.Reader) net.Conn {
	if br.Buffered() == 0 {
		return conn
	}
	return &prefixedConn{
		Conn: conn,
		r:    io.MultiReader(io.LimitReader(br, int64(br.Buffered())), conn),
	}
}

func readLimitedLine(br *bufio.Reader, maxBytes int) ([]byte, error) {
	var out []byte
	for {
		chunk, isPrefix, err := br.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(out)+len(chunk) > maxBytes {
			return nil, errors.New("remote: handshake frame exceeds limit")
		}
		out = append(out, chunk...)
		if !isPrefix {
			return out, nil
		}
	}
}

func constantTimeEqualString(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// ReverseLoopbackOptions configures the Runner-side loopback proxy for Server-initiated reverse-dial tunnels.
type ReverseLoopbackOptions struct {
	RunnerID         string
	ExpectedServerFP string
	ExpectedToken    string
	OnSessionReady   func(meta ReverseTunnelMeta)
	OnSessionClosed  func()
}

// ReverseLoopbackProxy binds a local 127.0.0.1 HTTP/WebSocket proxy that forwards Runner outbound
// requests (/ws/runner, /llm-proxy/*, /api/v1/runners/binary/*) over the active Server-initiated
// TLS 1.3 + yamux session.
type ReverseLoopbackProxy struct {
	identity *Identity
	opts     ReverseLoopbackOptions

	ln         net.Listener
	httpSrv    *http.Server
	localURL   string
	yamuxRound *http.Transport

	readyCh chan struct{}

	mu        sync.RWMutex
	yamuxSess *yamux.Session
	meta      ReverseTunnelMeta
	closed    bool
}

// NewReverseLoopbackProxy binds 127.0.0.1:0 and starts serving local loopback traffic.
func NewReverseLoopbackProxy(runnerIdentity *Identity, opts ReverseLoopbackOptions) (*ReverseLoopbackProxy, error) {
	if runnerIdentity == nil {
		return nil, errors.New("remote: runner identity is required")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	localURL := "http://" + ln.Addr().String()
	p := &ReverseLoopbackProxy{
		identity: runnerIdentity,
		opts:     opts,
		ln:       ln,
		localURL: localURL,
		readyCh:  make(chan struct{}, 1),
	}
	p.yamuxRound = &http.Transport{
		ForceAttemptHTTP2: false,
		MaxIdleConns:      32,
		IdleConnTimeout:   90 * time.Second,
		DialContext:       p.dialYamuxStream,
	}

	rev := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = "nex.reverse"
			pr.Out.Host = "nex.reverse"
		},
		Transport: p.yamuxRound,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": err.Error(),
			})
		},
	}

	p.httpSrv = &http.Server{
		Handler:           rev,
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() {
		_ = p.httpSrv.Serve(ln)
	}()
	return p, nil
}

// LocalURL returns http://127.0.0.1:<port>.
func (p *ReverseLoopbackProxy) LocalURL() string { return p.localURL }

// LocalWSURL returns ws://127.0.0.1:<port>/ws/runner.
func (p *ReverseLoopbackProxy) LocalWSURL() string {
	return "ws" + strings.TrimPrefix(p.localURL, "http") + "/ws/runner"
}

// ReadySignal returns a channel signaled whenever a fresh Server tunnel session becomes active.
func (p *ReverseLoopbackProxy) ReadySignal() <-chan struct{} {
	return p.readyCh
}

// HasActiveSession reports whether a live yamux session from nex-server is currently attached.
func (p *ReverseLoopbackProxy) HasActiveSession() bool {
	p.mu.RLock()
	sess := p.yamuxSess
	p.mu.RUnlock()
	return sess != nil && !sess.IsClosed()
}

func (p *ReverseLoopbackProxy) dialYamuxStream(_ context.Context, _, _ string) (net.Conn, error) {
	p.mu.RLock()
	sess := p.yamuxSess
	p.mu.RUnlock()
	if sess == nil || sess.IsClosed() {
		return nil, errors.New("remote: reverse tunnel not connected")
	}
	return sess.Open()
}

// AcceptConn upgrades an inbound TCP connection from nex-server with TLS 1.3 + auth handshake + yamux.Client,
// swaps it in as the active loopback tunnel session, and notifies ReadySignal / OnSessionReady.
func (p *ReverseLoopbackProxy) AcceptConn(ctx context.Context, rawConn net.Conn) (ReverseTunnelMeta, error) {
	if rawConn == nil {
		return ReverseTunnelMeta{}, errors.New("remote: nil conn")
	}
	p.mu.RLock()
	closed := p.closed
	p.mu.RUnlock()
	if closed {
		_ = rawConn.Close()
		return ReverseTunnelMeta{}, errors.New("remote: reverse loopback proxy closed")
	}

	expectedServerFP := strings.ToLower(strings.TrimSpace(p.opts.ExpectedServerFP))
	expectedToken := strings.TrimSpace(p.opts.ExpectedToken)
	if expectedServerFP == "" && expectedToken == "" {
		_ = rawConn.Close()
		return ReverseTunnelMeta{}, errors.New("remote: reverse listener requires either expected server fingerprint or pairing token")
	}

	tlsConn := tls.Server(rawConn, ReverseListenerTLSConfig(p.identity, expectedServerFP))
	hsCtx, hsCancel := context.WithTimeout(ctx, 10*time.Second)
	err := tlsConn.HandshakeContext(hsCtx)
	hsCancel()
	if err != nil {
		_ = tlsConn.Close()
		return ReverseTunnelMeta{}, err
	}

	state := tlsConn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		_ = tlsConn.Close()
		return ReverseTunnelMeta{}, errors.New("remote: missing server peer certificate")
	}
	serverFP, err := FingerprintFromCert(state.PeerCertificates[0].Raw)
	if err != nil {
		_ = tlsConn.Close()
		return ReverseTunnelMeta{}, err
	}

	// Pre-yamux JSON auth handshake (1 newline-delimited request + response).
	_ = tlsConn.SetDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReaderSize(tlsConn, 4096)
	line, err := readLimitedLine(br, reverseHandshakeMaxLine)
	if err != nil {
		_ = tlsConn.Close()
		return ReverseTunnelMeta{}, fmt.Errorf("remote: read reverse handshake: %w", err)
	}
	var req reverseHandshakeReq
	if err := json.Unmarshal(line, &req); err != nil || req.Version != reverseHandshakeVersion {
		writeHandshakeResp(tlsConn, reverseHandshakeResp{OK: false, Error: "invalid handshake"})
		_ = tlsConn.Close()
		return ReverseTunnelMeta{}, errors.New("remote: invalid reverse handshake frame")
	}
	if expectedServerFP != "" && !constantTimeEqualString(serverFP, expectedServerFP) {
		writeHandshakeResp(tlsConn, reverseHandshakeResp{OK: false, Error: "server fingerprint mismatch"})
		_ = tlsConn.Close()
		return ReverseTunnelMeta{}, errors.New("remote: server fingerprint mismatch")
	}
	if expectedToken != "" && !constantTimeEqualString(strings.TrimSpace(req.Token), expectedToken) {
		writeHandshakeResp(tlsConn, reverseHandshakeResp{OK: false, Error: "unauthorized token"})
		_ = tlsConn.Close()
		return ReverseTunnelMeta{}, errors.New("remote: unauthorized reverse handshake token")
	}

	resp := reverseHandshakeResp{
		OK:       true,
		RunnerID: p.opts.RunnerID,
		RunnerFP: p.identity.Fingerprint,
	}
	if err := writeHandshakeResp(tlsConn, resp); err != nil {
		_ = tlsConn.Close()
		return ReverseTunnelMeta{}, fmt.Errorf("remote: write reverse handshake resp: %w", err)
	}
	_ = tlsConn.SetDeadline(time.Time{})

	yamuxConn := wrapBufferedConn(tlsConn, br)
	sess, err := yamux.Client(yamuxConn, reverseYamuxConfig())
	if err != nil {
		_ = tlsConn.Close()
		return ReverseTunnelMeta{}, err
	}

	meta := ReverseTunnelMeta{
		RunnerID: p.opts.RunnerID,
		RunnerFP: p.identity.Fingerprint,
		ServerFP: serverFP,
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = sess.Close()
		return ReverseTunnelMeta{}, errors.New("remote: reverse loopback proxy closed")
	}
	oldSess := p.yamuxSess
	p.yamuxSess = sess
	p.meta = meta
	p.mu.Unlock()

	if oldSess != nil && oldSess != sess {
		_ = oldSess.Close()
	}
	p.yamuxRound.CloseIdleConnections()

	select {
	case p.readyCh <- struct{}{}:
	default:
	}

	if p.opts.OnSessionReady != nil {
		p.opts.OnSessionReady(meta)
	}

	go func(s *yamux.Session) {
		<-s.CloseChan()
		p.mu.Lock()
		isCurrent := p.yamuxSess == s
		if isCurrent {
			p.yamuxSess = nil
		}
		p.mu.Unlock()
		if isCurrent && p.opts.OnSessionClosed != nil {
			p.opts.OnSessionClosed()
		}
	}(sess)

	return meta, nil
}

// ServeListener accepts inbound Server TCP connections on ln until ctx is cancelled or ln is closed.
func (p *ReverseLoopbackProxy) ServeListener(ctx context.Context, ln net.Listener, onConnErr func(remoteAddr string, err error)) error {
	if ln == nil {
		return errors.New("remote: nil listener")
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-done:
		}
	}()
	defer close(done)

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		go func(c net.Conn) {
			addr := c.RemoteAddr().String()
			if _, aErr := p.AcceptConn(ctx, c); aErr != nil && onConnErr != nil {
				onConnErr(addr, aErr)
			}
		}(conn)
	}
}

// Close shuts down the local loopback HTTP server and any active yamux tunnel session.
func (p *ReverseLoopbackProxy) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	sess := p.yamuxSess
	p.yamuxSess = nil
	p.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
	p.yamuxRound.CloseIdleConnections()
	return p.httpSrv.Close()
}

func writeHandshakeResp(w io.Writer, resp reverseHandshakeResp) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}

// ReverseDialOptions configures Server -> Runner active dial + reverse HTTP/WS serving.
type ReverseDialOptions struct {
	DialAddr         string
	ExpectedRunnerFP string
	Token            string
	ServerIdentity   *Identity
	DialTimeout      time.Duration
	Handler          http.Handler
	TargetID         string
	OnConnected      func(meta ReverseTunnelMeta)
}

// DialReverseRunnerTunnel connects from nex-server to a listening nex-runner (:18090), verifies TLS 1.3
// + auth handshake, upgrades to yamux.Server (4 MiB stream window), and serves HTTP/WS requests through
// opts.Handler until the tunnel closes or ctx is cancelled.
func DialReverseRunnerTunnel(ctx context.Context, opts ReverseDialOptions) error {
	if opts.ServerIdentity == nil || opts.Handler == nil || strings.TrimSpace(opts.DialAddr) == "" {
		return errors.New("remote: invalid DialReverseRunnerTunnel options")
	}
	timeout := opts.DialTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 15 * time.Second}
	rawConn, err := dialer.DialContext(ctx, "tcp", strings.TrimSpace(opts.DialAddr))
	if err != nil {
		return err
	}

	tlsConn := tls.Client(rawConn, ReverseDialClientTLSConfig(opts.ServerIdentity, opts.ExpectedRunnerFP))
	hsCtx, hsCancel := context.WithTimeout(ctx, 10*time.Second)
	err = tlsConn.HandshakeContext(hsCtx)
	hsCancel()
	if err != nil {
		_ = tlsConn.Close()
		return err
	}

	state := tlsConn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		_ = tlsConn.Close()
		return errors.New("remote: missing runner certificate after handshake")
	}
	runnerFP, err := FingerprintFromCert(state.PeerCertificates[0].Raw)
	if err != nil {
		_ = tlsConn.Close()
		return err
	}

	// Send pre-yamux JSON auth handshake request and verify Runner's response.
	_ = tlsConn.SetDeadline(time.Now().Add(10 * time.Second))
	reqBytes, err := json.Marshal(reverseHandshakeReq{
		Version:      reverseHandshakeVersion,
		Token:        strings.TrimSpace(opts.Token),
		ServerNodeID: opts.ServerIdentity.NodeID,
		ServerFP:     opts.ServerIdentity.Fingerprint,
	})
	if err != nil {
		_ = tlsConn.Close()
		return err
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := tlsConn.Write(reqBytes); err != nil {
		_ = tlsConn.Close()
		return fmt.Errorf("remote: write reverse handshake: %w", err)
	}

	br := bufio.NewReaderSize(tlsConn, 4096)
	respLine, err := readLimitedLine(br, reverseHandshakeMaxLine)
	if err != nil {
		_ = tlsConn.Close()
		return fmt.Errorf("remote: read reverse handshake response: %w", err)
	}
	var resp reverseHandshakeResp
	if err := json.Unmarshal(respLine, &resp); err != nil {
		_ = tlsConn.Close()
		return fmt.Errorf("remote: decode reverse handshake response: %w", err)
	}
	if !resp.OK {
		_ = tlsConn.Close()
		msg := strings.TrimSpace(resp.Error)
		if msg == "" {
			msg = "rejected by runner"
		}
		return fmt.Errorf("remote: reverse handshake failed: %s", msg)
	}
	_ = tlsConn.SetDeadline(time.Time{})

	yamuxConn := wrapBufferedConn(tlsConn, br)
	sess, err := yamux.Server(yamuxConn, reverseYamuxConfig())
	if err != nil {
		_ = tlsConn.Close()
		return err
	}

	meta := ReverseTunnelMeta{
		RunnerID: strings.TrimSpace(resp.RunnerID),
		RunnerFP: runnerFP,
		ServerFP: opts.ServerIdentity.Fingerprint,
	}
	if opts.OnConnected != nil {
		opts.OnConnected(meta)
	}

	peerInfo := PeerInfo{
		PubKeyFP:  runnerFP,
		DeviceID:  strings.TrimSpace(opts.TargetID),
		Transport: "reverse_dial",
	}

	return ServeReverseHTTP(ctx, sess, opts.Handler, peerInfo)
}

// ServeReverseHTTP serves HTTP/WebSocket streams arriving over a reverse-dial yamux.Session.
func ServeReverseHTTP(ctx context.Context, sess *yamux.Session, handler http.Handler, peerInfo PeerInfo) error {
	if sess == nil || handler == nil {
		return errors.New("remote: invalid ServeReverseHTTP arguments")
	}
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 30 * time.Second,
		ConnContext: func(baseCtx context.Context, _ net.Conn) context.Context {
			return WithPeerInfo(baseCtx, peerInfo)
		},
	}

	done := make(chan struct{})
	var closeOnce sync.Once
	closeAll := func() {
		closeOnce.Do(func() {
			_ = httpSrv.Close()
			_ = sess.Close()
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			closeAll()
		case <-done:
		}
	}()

	err := httpSrv.Serve(sess)
	close(done)
	closeAll()
	if err != nil && ctx.Err() == nil {
		log.Printf("nex-remote: reverse tunnel ended (target=%s fp=%s): %v", peerInfo.DeviceID, ShortFingerprint(peerInfo.PubKeyFP), err)
	}
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, yamux.ErrSessionShutdown) || errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
