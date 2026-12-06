package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nex-harness/nex/pkg/remote"
)

const (
	lanAccessKVKey          = "lan_access_config"
	defaultLANAccessPort    = 18081
	minStrongPasswordLength = 20
)

// Error codes returned in the "code" field so clients can render localized messages.
const (
	lanErrUnsupported      = "lan_unsupported"
	lanErrPasswordRequired = "lan_password_required"
	lanErrWeakPassword     = "weak_password"
	lanErrInvalidPort      = "invalid_port"
	lanErrPortUnavailable  = "port_unavailable"
)

type lanAccessConfig struct {
	Enabled bool `json:"enabled"`
	Port    int  `json:"port"`
}

// isStrongPassword enforces the LAN access policy: >=20 characters containing
// upper-case, lower-case, digit, and special (non-alphanumeric, non-space) characters.
func isStrongPassword(pwd string) bool {
	if utf8.RuneCountInString(pwd) < minStrongPasswordLength {
		return false
	}
	var upper, lower, digit, special bool
	for _, r := range pwd {
		switch {
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsLower(r):
			lower = true
		case unicode.IsDigit(r):
			digit = true
		case unicode.IsSpace(r):
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			special = true
		}
	}
	return upper && lower && digit && special
}

func writeErrCode(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": msg, "code": code})
}

func (s *Server) loadLANAccessConfig(ctx context.Context) lanAccessConfig {
	cfg := lanAccessConfig{Port: defaultLANAccessPort}
	raw, err := s.store.GetKVSetting(ctx, lanAccessKVKey)
	if err == nil && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	if cfg.Port <= 0 {
		cfg.Port = defaultLANAccessPort
	}
	return cfg
}

func (s *Server) saveLANAccessConfig(ctx context.Context, cfg lanAccessConfig) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.store.SetKVSetting(ctx, lanAccessKVKey, string(b))
}

// lanAccessEnabled reports whether LAN access is currently configured on.
func (s *Server) lanAccessEnabled(ctx context.Context) bool {
	return s.cfg.LANAccessSupported && s.loadLANAccessConfig(ctx).Enabled
}

// lanGuard wraps the root handler for the LAN listener: it refuses all traffic unless a
// strong Web password is configured and never exposes the unauthenticated LLM proxy.
func (s *Server) lanGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/llm-proxy/") {
			http.Error(w, "llm proxy is not available over LAN", http.StatusForbidden)
			return
		}
		auth := s.loadWebAuthConfig(r.Context())
		if strings.TrimSpace(auth.PasswordHash) == "" || !auth.PasswordStrong {
			http.Error(w, "LAN access requires a strong Web password", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// startLANListener binds 0.0.0.0:port (all interfaces) and serves the guarded handler.
func (s *Server) startLANListener(port int) error {
	s.lanMu.Lock()
	defer s.lanMu.Unlock()
	if s.lanSrv != nil && s.lanPort == port {
		return nil
	}
	s.stopLANListenerLocked()
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		s.lanErr = err.Error()
		return err
	}
	srv := &http.Server{Handler: s.lanGuard(s.Handler()), ReadHeaderTimeout: 15 * time.Second}
	s.lanSrv = srv
	s.lanPort = port
	s.lanErr = ""
	go func() { _ = srv.Serve(ln) }()
	if s.remoteMgr != nil {
		s.remoteMgr.SetLANPort(port)
	}
	return nil
}

func (s *Server) stopLANListener() {
	s.lanMu.Lock()
	defer s.lanMu.Unlock()
	s.stopLANListenerLocked()
	s.lanErr = ""
}

func (s *Server) stopLANListenerLocked() {
	if s.lanSrv != nil {
		_ = s.lanSrv.Close()
		s.lanSrv = nil
	}
	s.lanPort = 0
	if s.remoteMgr != nil {
		s.remoteMgr.SetLANPort(0)
	}
}

// restoreLANAccess re-binds the LAN listener on startup when it was left enabled.
func (s *Server) restoreLANAccess(ctx context.Context) {
	if !s.cfg.LANAccessSupported {
		return
	}
	cfg := s.loadLANAccessConfig(ctx)
	if !cfg.Enabled {
		return
	}
	auth := s.loadWebAuthConfig(ctx)
	if strings.TrimSpace(auth.PasswordHash) == "" || !auth.PasswordStrong {
		s.lanMu.Lock()
		s.lanErr = "LAN access requires a strong Web password"
		s.lanMu.Unlock()
		return
	}
	_ = s.startLANListener(cfg.Port)
}

func (s *Server) lanAccessStatus(ctx context.Context) map[string]any {
	cfg := s.loadLANAccessConfig(ctx)
	auth := s.loadWebAuthConfig(ctx)
	s.lanMu.Lock()
	listening := s.lanSrv != nil
	port := s.lanPort
	lastErr := s.lanErr
	s.lanMu.Unlock()
	addrs := []remote.LANAddress{}
	if listening {
		if found := remote.DiscoverLANAddresses(port); len(found) > 0 {
			addrs = found
		}
	}
	urls := make([]string, 0, len(addrs))
	for _, a := range addrs {
		urls = append(urls, a.URL)
	}
	return map[string]any{
		"supported":        s.cfg.LANAccessSupported,
		"enabled":          cfg.Enabled,
		"port":             cfg.Port,
		"listening":        listening,
		"urls":             urls,
		"addresses":        addrs,
		"error":            lastErr,
		"password_enabled": strings.TrimSpace(auth.PasswordHash) != "",
		"password_strong":  strings.TrimSpace(auth.PasswordHash) != "" && auth.PasswordStrong,
	}
}

func (s *Server) handleLANAccess(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.lanAccessStatus(r.Context()))
	case http.MethodPut, http.MethodPost:
		if !s.cfg.LANAccessSupported {
			writeErrCode(w, http.StatusBadRequest, lanErrUnsupported, "LAN access is only available on the desktop app")
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
			Port    int  `json:"port"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		cfg := s.loadLANAccessConfig(r.Context())
		if body.Port != 0 {
			if body.Port < 1024 || body.Port > 65535 {
				writeErrCode(w, http.StatusBadRequest, lanErrInvalidPort, "port must be between 1024 and 65535")
				return
			}
			cfg.Port = body.Port
		}

		// Hold s.mu so the password cannot be removed or weakened concurrently.
		s.mu.Lock()
		defer s.mu.Unlock()
		if body.Enabled {
			auth := s.loadWebAuthConfig(r.Context())
			if strings.TrimSpace(auth.PasswordHash) == "" {
				writeErrCode(w, http.StatusBadRequest, lanErrPasswordRequired, "set a Web password before enabling LAN access")
				return
			}
			if !auth.PasswordStrong {
				writeErrCode(w, http.StatusBadRequest, lanErrWeakPassword, "the Web password is too weak for LAN access")
				return
			}
			if err := s.startLANListener(cfg.Port); err != nil {
				writeErrCode(w, http.StatusConflict, lanErrPortUnavailable, err.Error())
				return
			}
		} else {
			s.stopLANListener()
		}
		cfg.Enabled = body.Enabled
		if err := s.saveLANAccessConfig(r.Context(), cfg); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, s.lanAccessStatus(r.Context()))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
