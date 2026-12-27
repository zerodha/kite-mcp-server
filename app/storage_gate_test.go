package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zerodha/kite-mcp-server/internal/storage"
)

type failingState struct{ err error }

func (s failingState) Load(string) (map[string]json.RawMessage, error) { return nil, s.err }
func (s failingState) Apply(...storage.Change) error                   { return s.err }
func (s failingState) Check() error                                    { return s.err }
func (s failingState) Close() error                                    { return nil }

func TestStorageGateExemptsAdmin(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	gate := storageGate(failingState{err: errors.New("boom")}, next)

	for path, want := range map[string]int{
		"/mcp":                        http.StatusServiceUnavailable,
		"/token":                      http.StatusServiceUnavailable,
		"/admin/some-secret/metrics":  http.StatusTeapot, // exempt: diagnostics during outage
		"/administrator":              http.StatusServiceUnavailable,
	} {
		rec := httptest.NewRecorder()
		gate.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil))
		if rec.Code != want {
			t.Errorf("path %s: got %d, want %d", path, rec.Code, want)
		}
	}
}

func TestStorageGatePassesThroughWhenHealthy(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	gate := storageGate(nil, next)

	rec := httptest.NewRecorder()
	gate.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.test/mcp", nil))
	if rec.Code != http.StatusTeapot {
		t.Errorf("got %d, want %d", rec.Code, http.StatusTeapot)
	}
}
