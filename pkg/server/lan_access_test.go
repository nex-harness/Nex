package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nex-harness/nex/pkg/store"
)

const testStrongPassword = "Correct-Horse-Battery-9-Staple"

func TestIsStrongPassword(t *testing.T) {
	cases := map[string]bool{
		testStrongPassword:        true,
		"Aa1!Aa1!Aa1!Aa1!Aa1!":    true,  // exactly 20
		"Aa1!Aa1!Aa1!Aa1!Aa1":     false, // 19 chars
		"aaaaaaaaaaaaaaaaaaa1!":   false, // no upper
		"AAAAAAAAAAAAAAAAAAA1!":   false, // no lower
		"Aaaaaaaaaaaaaaaaaaaa!":   false, // no digit
		"Aaaaaaaaaaaaaaaaaaaa1":   false, // no special
		"Aaaaaaaaa aaaaaaaaaa1":   false, // space is not special
		"Пароль-Надёжный-2026-Ок": true,  // unicode letters count
	}
	for pwd, want := range cases {
		if got := isStrongPassword(pwd); got != want {
			t.Errorf("isStrongPassword(%q) = %v, want %v", pwd, got, want)
		}
	}
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func newLANTestServer(t *testing.T, supported bool) (*Server, *httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv, err := New(Config{Store: st, LANAccessSupported: supported})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, st
}

func doJSON(t *testing.T, method, url, token string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, url, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestLANAccessUnsupportedOnStandaloneServer(t *testing.T) {
	_, ts, _ := newLANTestServer(t, false)
	code, body := doJSON(t, http.MethodGet, ts.URL+"/api/v1/lan-access", "", nil)
	if code != http.StatusOK || body["supported"] != false {
		t.Fatalf("GET status=%d body=%v", code, body)
	}
	code, body = doJSON(t, http.MethodPut, ts.URL+"/api/v1/lan-access", "", map[string]any{"enabled": true})
	if code != http.StatusBadRequest || body["code"] != lanErrUnsupported {
		t.Fatalf("PUT status=%d body=%v", code, body)
	}
}

func TestLANAccessRequiresStrongPassword(t *testing.T) {
	_, ts, _ := newLANTestServer(t, true)
	port := freeTCPPort(t)

	// No password -> rejected.
	code, body := doJSON(t, http.MethodPut, ts.URL+"/api/v1/lan-access", "", map[string]any{"enabled": true, "port": port})
	if code != http.StatusBadRequest || body["code"] != lanErrPasswordRequired {
		t.Fatalf("no password: status=%d body=%v", code, body)
	}

	// Weak password -> rejected.
	code, body = doJSON(t, http.MethodPut, ts.URL+"/api/v1/auth/password", "", map[string]any{"new_password": "weakpass"})
	if code != http.StatusOK {
		t.Fatalf("set weak pwd: %d %v", code, body)
	}
	tok, _ := body["token"].(string)
	code, body = doJSON(t, http.MethodPut, ts.URL+"/api/v1/lan-access", tok, map[string]any{"enabled": true, "port": port})
	if code != http.StatusBadRequest || body["code"] != lanErrWeakPassword {
		t.Fatalf("weak password: status=%d body=%v", code, body)
	}

	// Strong password -> listener starts on all interfaces.
	code, body = doJSON(t, http.MethodPut, ts.URL+"/api/v1/auth/password", tok, map[string]any{"current_password": "weakpass", "new_password": testStrongPassword})
	if code != http.StatusOK {
		t.Fatalf("set strong pwd: %d %v", code, body)
	}
	tok, _ = body["token"].(string)
	code, body = doJSON(t, http.MethodPut, ts.URL+"/api/v1/lan-access", tok, map[string]any{"enabled": true, "port": port})
	if code != http.StatusOK || body["listening"] != true || body["enabled"] != true {
		t.Fatalf("enable: status=%d body=%v", code, body)
	}

	lanURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	// API over LAN listener still requires auth.
	if code, _ := doJSON(t, http.MethodGet, lanURL+"/api/v1/preferences", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("LAN unauthenticated API status=%d, want 401", code)
	}
	if code, _ := doJSON(t, http.MethodGet, lanURL+"/api/v1/preferences", tok, nil); code != http.StatusOK {
		t.Fatalf("LAN authenticated API status=%d, want 200", code)
	}
	// LLM proxy is never exposed over LAN.
	if code, _ := doJSON(t, http.MethodGet, lanURL+"/llm-proxy/p1/v1/models", "", nil); code != http.StatusForbidden {
		t.Fatalf("LAN llm-proxy status=%d, want 403", code)
	}

	// While LAN is on: weak password change and password removal are refused.
	code, body = doJSON(t, http.MethodPut, ts.URL+"/api/v1/auth/password", tok, map[string]any{"current_password": testStrongPassword, "new_password": "Short1!"})
	if code != http.StatusBadRequest || body["code"] != lanErrWeakPassword {
		t.Fatalf("weak change while LAN on: status=%d body=%v", code, body)
	}
	code, body = doJSON(t, http.MethodPut, ts.URL+"/api/v1/auth/password", tok, map[string]any{"current_password": testStrongPassword, "new_password": ""})
	if code != http.StatusConflict || body["code"] != lanErrPasswordRequired {
		t.Fatalf("remove pwd while LAN on: status=%d body=%v", code, body)
	}

	// Disable -> listener closed.
	code, body = doJSON(t, http.MethodPut, ts.URL+"/api/v1/lan-access", tok, map[string]any{"enabled": false})
	if code != http.StatusOK || body["listening"] != false {
		t.Fatalf("disable: status=%d body=%v", code, body)
	}
	if _, err := http.Get(lanURL + "/api/v1/health"); err == nil {
		t.Fatalf("LAN listener still reachable after disable")
	}
}

func TestLANAccessRestoredOnRestart(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	port := freeTCPPort(t)

	srv1, err := New(Config{Store: st, LANAccessSupported: true})
	if err != nil {
		t.Fatal(err)
	}
	ts1 := httptest.NewServer(srv1.Handler())
	_, body := doJSON(t, http.MethodPut, ts1.URL+"/api/v1/auth/password", "", map[string]any{"new_password": testStrongPassword})
	tok, _ := body["token"].(string)
	if code, body := doJSON(t, http.MethodPut, ts1.URL+"/api/v1/lan-access", tok, map[string]any{"enabled": true, "port": port}); code != http.StatusOK {
		t.Fatalf("enable: %d %v", code, body)
	}
	ts1.Close()
	_ = srv1.Close()

	srv2, err := New(Config{Store: st, LANAccessSupported: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv2.Close() })
	res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/v1/health", port))
	if err != nil {
		t.Fatalf("LAN listener not restored: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("restored health status=%d", res.StatusCode)
	}
}
