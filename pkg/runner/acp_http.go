package runner

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// acpMCPPath is the single endpoint exposed to the ACP client.
	acpMCPPath = "/mcp"
	// acpMCPName is the server name advertised to the ACP client.
	acpMCPName = "nex"
)

// serveACPMCP exposes srv over a loopback-only Streamable HTTP MCP endpoint and
// returns the ACP "mcpServers" descriptor list plus a cleanup function.
//
// The endpoint is bound to 127.0.0.1:0 (ephemeral port) and protected by:
//   - an exact Host header check (must equal the listener address),
//   - a rejection of any request carrying an Origin header,
//   - a 32-byte crypto/rand bearer token compared in constant time.
func serveACPMCP(ctx context.Context, srv *mcp.Server) ([]map[string]any, func(), error) {
	if srv == nil {
		return nil, nil, errors.New("acp mcp: nil server")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, fmt.Errorf("acp mcp: listen: %w", err)
	}

	token, err := newACPBearerToken()
	if err != nil {
		_ = ln.Close()
		return nil, nil, fmt.Errorf("acp mcp: generate token: %w", err)
	}

	addr := ln.Addr().String()
	handler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	)

	mux := http.NewServeMux()
	// Exact-path registration: only "/mcp" is routed, all other paths 404.
	mux.Handle(acpMCPPath, acpMCPGuard(addr, token, handler))

	httpSrv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Tool calls may block waiting on human approval or long-running
		// subagents/browser actions; bound lifetime via BaseContext instead.
		WriteTimeout:   0,
		IdleTimeout:    60 * time.Second,
		MaxHeaderBytes: 1 << 20,
		BaseContext:    func(net.Listener) context.Context { return ctx },
	}

	done := make(chan struct{})
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			close(done)
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := httpSrv.Shutdown(shutdownCtx); err != nil {
				_ = httpSrv.Close()
			}
			_ = ln.Close()
		})
	}

	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			cleanup()
		}
	}()

	// Tear the endpoint down when the caller cancels ctx.
	go func() {
		select {
		case <-ctx.Done():
			cleanup()
		case <-done:
		}
	}()

	servers := []map[string]any{{
		"type": "http",
		"name": acpMCPName,
		"url":  "http://" + addr + acpMCPPath,
		"headers": []map[string]string{{
			"name":  "Authorization",
			"value": "Bearer " + token,
		}},
	}}
	return servers, cleanup, nil
}

// newACPBearerToken returns a 32-byte crypto/rand token, base64url encoded.
func newACPBearerToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// acpMCPGuard enforces the Host / Origin / bearer-token policy before handing
// the request to the MCP SDK handler.
func acpMCPGuard(addr, token string, next http.Handler) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="nex"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
