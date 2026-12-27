package oauth

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func clientIPTestServer() *Server {
	return &Server{trustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}
}

func clientIPRequest(remote string, xff ...string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://example.test/token", nil)
	r.RemoteAddr = remote
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func TestClientIPJoinsAllXFFHeaders(t *testing.T) {
	s := clientIPTestServer()
	got := s.ClientIP(clientIPRequest("10.0.0.1:443", "9.9.9.9", "8.8.8.8"))
	if got != "8.8.8.8" {
		t.Errorf("ClientIP = %q, want 8.8.8.8", got)
	}
}

func TestClientIPStopsAtUnparseableHop(t *testing.T) {
	s := clientIPTestServer()
	got := s.ClientIP(clientIPRequest("10.0.0.1:443", "7.7.7.7, unknown"))
	if got != "10.0.0.1" {
		t.Errorf("ClientIP = %q, want peer fallback 10.0.0.1", got)
	}
}

func TestClientIPMappedPeerMatchesIPv4Trust(t *testing.T) {
	s := clientIPTestServer()
	got := s.ClientIP(clientIPRequest("[::ffff:10.0.0.1]:443", "8.8.8.8"))
	if got != "8.8.8.8" {
		t.Errorf("ClientIP = %q, want 8.8.8.8 via trusted mapped peer", got)
	}
}
