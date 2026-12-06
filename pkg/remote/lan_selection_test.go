package remote

import (
	"net/http"
	"reflect"
	"testing"
	"time"
)

func TestFilterURLsKeepsCandidateOrderAndIgnoresUnknown(t *testing.T) {
	cands := []string{"http://10.0.0.2:1", "http://192.168.1.5:1", "http://100.64.0.1:1"}
	got := filterURLs(cands, []string{"http://100.64.0.1:1/", "http://evil.example:1", "http://10.0.0.2:1"})
	want := []string{"http://10.0.0.2:1", "http://100.64.0.1:1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filterURLs = %v, want %v", got, want)
	}
	if got := filterURLs(cands, []string{}); len(got) != 0 {
		t.Fatalf("empty selection should select nothing, got %v", got)
	}
}

func TestDiscoverLANAddressesHasNoCapAndMatchesURLs(t *testing.T) {
	addrs := DiscoverLANAddresses(18081)
	urls := DiscoverLANURLs(18081)
	if len(addrs) != len(urls) {
		t.Fatalf("addresses=%d urls=%d", len(addrs), len(urls))
	}
	for i, a := range addrs {
		if a.URL != urls[i] || a.Interface == "" || a.IP == "" {
			t.Fatalf("bad address %+v (url %s)", a, urls[i])
		}
	}
}

func newTestHostManager(t *testing.T, loopback bool) *HostManager {
	t.Helper()
	m, err := NewHostManager(HostManagerOptions{
		DataDir:      t.TempDir(),
		ListenPort:   45678,
		LoopbackOnly: loopback,
		Handler:      http.NotFoundHandler(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

func TestLoopbackOnlyHostAdvertisesLANOnlyWhenLANPortSet(t *testing.T) {
	m := newTestHostManager(t, true)
	st := m.Status()
	if len(st.LANURLs) != 0 || !st.LoopbackOnly {
		t.Fatalf("loopback host must not advertise loopback port: lan=%v loopback_only=%v", st.LANURLs, st.LoopbackOnly)
	}
	m.SetLANPort(18081)
	st = m.Status()
	if st.LoopbackOnly {
		t.Fatalf("loopback_only should be false once LAN port is open")
	}
	for _, u := range st.LANURLs {
		if want := ":18081"; u[len(u)-len(want):] != want {
			t.Fatalf("LAN URL %s does not use LAN port", u)
		}
	}
}

func TestPairingSelectionIsGrantedOnConsume(t *testing.T) {
	m := newTestHostManager(t, false)
	m.ApplyConfig(HostConfig{Enabled: false, PreferLAN: true, DirectURLs: []string{"https://a.example", "https://b.example"}})
	ps, err := m.StartPairingWithOptions(time.Minute, PairingOptions{LANURLs: []string{}, DirectURLs: []string{"https://b.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ps.LANURLs) != 0 || !reflect.DeepEqual(ps.DirectURLs, []string{"https://b.example"}) {
		t.Fatalf("session lan=%v direct=%v", ps.LANURLs, ps.DirectURLs)
	}
	inv, err := ParsePairingURI(ps.PairURI)
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.LANURLs) != 0 || !reflect.DeepEqual(inv.DirectURLs, []string{"https://b.example"}) {
		t.Fatalf("invite lan=%v direct=%v", inv.LANURLs, inv.DirectURLs)
	}
	grant, ok := m.ConsumePairingGrant(ps.Token)
	if !ok || !reflect.DeepEqual(grant.DirectURLs, []string{"https://b.example"}) || len(grant.LANURLs) != 0 {
		t.Fatalf("grant ok=%v %+v", ok, grant)
	}
	if _, ok := m.ConsumePairingGrant(ps.Token); ok {
		t.Fatalf("pairing token must be single-use")
	}
}
