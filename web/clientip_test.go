package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func clientIPRequest(remote string, xff ...string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://example.test/authorize", nil)
	r.RemoteAddr = remote
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func TestClientIPJoinsAllXFFHeaders(t *testing.T) {
	m := NewRateLimiter("10.0.0.0/8")
	// Attacker-supplied first header must not shadow the proxy-appended peer:
	// the rightmost untrusted hop across the joined chain wins.
	got := m.clientIP(clientIPRequest("10.0.0.1:443", "9.9.9.9", "8.8.8.8"))
	if got != "8.8.8.8" {
		t.Errorf("clientIP = %q, want 8.8.8.8", got)
	}
}

func TestClientIPStopsAtUnparseableHop(t *testing.T) {
	m := NewRateLimiter("10.0.0.0/8")
	got := m.clientIP(clientIPRequest("10.0.0.1:443", "7.7.7.7, unknown"))
	if got != "10.0.0.1" {
		t.Errorf("clientIP = %q, want peer fallback 10.0.0.1", got)
	}
}

func TestClientIPMappedPeerMatchesIPv4Trust(t *testing.T) {
	m := NewRateLimiter("10.0.0.0/8")
	got := m.clientIP(clientIPRequest("[::ffff:10.0.0.1]:443", "8.8.8.8"))
	if got != "8.8.8.8" {
		t.Errorf("clientIP = %q, want 8.8.8.8 via trusted mapped peer", got)
	}
}

func TestClientIPUntrustedPeerIgnoresXFF(t *testing.T) {
	m := NewRateLimiter("10.0.0.0/8")
	got := m.clientIP(clientIPRequest("203.0.113.9:443", "9.9.9.9"))
	if got != "203.0.113.9" {
		t.Errorf("clientIP = %q, want peer 203.0.113.9", got)
	}
}
