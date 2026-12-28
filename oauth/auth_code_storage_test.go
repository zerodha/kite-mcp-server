package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zerodha/kite-mcp-server/internal/storage"
)

type authCodeTestState struct {
	checkErr error
	apply    func(...storage.Change) error
}

func (s *authCodeTestState) Load(string) (map[string]json.RawMessage, error) {
	return map[string]json.RawMessage{}, nil
}

func (s *authCodeTestState) Apply(changes ...storage.Change) error {
	if s.apply != nil {
		return s.apply(changes...)
	}
	return nil
}

func (s *authCodeTestState) Check() error { return s.checkErr }
func (s *authCodeTestState) Close() error { return nil }

func newAuthCodeTestServer(state storage.State) *Server {
	return New(Config{
		State:     state,
		Issuer:    "https://mcp.example",
		JWTSecret: []byte(strings.Repeat("s", 32)),
	})
}

func testAuthCodeChallenge() string {
	hash := sha256.Sum256([]byte(strings.Repeat("v", 43)))
	return base64.RawURLEncoding.EncodeToString(hash[:])
}

func createTestAuthCode(t *testing.T, s *Server) string {
	t.Helper()
	code, err := s.CreateAuthCode("client", "https://client.example/cb", "user", "session", testAuthCodeChallenge())
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func testTokenRequest(code string) *TokenRequest {
	return &TokenRequest{
		Code:         code,
		ClientID:     "client",
		RedirectURI:  "https://client.example/cb",
		CodeVerifier: strings.Repeat("v", 43),
	}
}

type authCodeExchangeResult struct {
	token string
	err   error
}

func exchangeAuthCodeAsync(s *Server, code string) <-chan authCodeExchangeResult {
	result := make(chan authCodeExchangeResult, 1)
	go func() {
		token, err := s.ExchangeCode(testTokenRequest(code))
		result <- authCodeExchangeResult{token: token, err: err}
	}()
	return result
}

func awaitAuthOperation[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for concurrent auth operation")
		var zero T
		return zero
	}
}

func TestExchangeReleasesLockDuringStorageIO(t *testing.T) {
	t.Run("delete", func(t *testing.T) {
		var blockedCode string
		entered := make(chan struct{})
		release := make(chan struct{})
		var enteredOnce, releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)

		state := &authCodeTestState{}
		state.apply = func(changes ...storage.Change) error {
			for _, change := range changes {
				if change.Key == blockedCode && change.Value == nil {
					enteredOnce.Do(func() {
						close(entered)
						<-release
					})
				}
			}
			return nil
		}
		s := newAuthCodeTestServer(state)
		blockedCode = createTestAuthCode(t, s)
		otherCode := createTestAuthCode(t, s)

		first := exchangeAuthCodeAsync(s, blockedCode)
		awaitAuthOperation(t, entered)

		replay := exchangeAuthCodeAsync(s, blockedCode)
		if result := awaitAuthOperation(t, replay); result.err == nil || !strings.Contains(result.err.Error(), "invalid authorization code") {
			t.Fatalf("concurrent replay while delete blocked = %v; want invalid authorization code", result.err)
		}
		other := exchangeAuthCodeAsync(s, otherCode)
		if result := awaitAuthOperation(t, other); result.err != nil || result.token == "" {
			t.Fatalf("unrelated exchange blocked by storage delete: %v", result.err)
		}

		unblock()
		if result := awaitAuthOperation(t, first); result.err != nil || result.token == "" {
			t.Fatalf("blocked exchange failed: %v", result.err)
		}
	})

	t.Run("cleanup", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		var enteredOnce, releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)

		state := &authCodeTestState{}
		state.apply = func(changes ...storage.Change) error {
			for _, change := range changes {
				if change.Key == "expired" && change.Value == nil {
					enteredOnce.Do(func() {
						close(entered)
						<-release
					})
				}
			}
			return nil
		}
		s := newAuthCodeTestServer(state)
		validCode := createTestAuthCode(t, s)
		s.mu.Lock()
		s.lastAuthCodeCleanup = time.Time{}
		s.authCodes.Set("expired", &AuthCode{Code: "expired", ExpiresAt: time.Now().Add(-time.Minute)})
		s.mu.Unlock()

		cleanup := make(chan error, 1)
		go func() {
			_, err := s.ExchangeCode(&TokenRequest{Code: "unknown"})
			cleanup <- err
		}()
		awaitAuthOperation(t, entered)

		exchange := exchangeAuthCodeAsync(s, validCode)
		if result := awaitAuthOperation(t, exchange); result.err != nil || result.token == "" {
			t.Fatalf("exchange blocked by cleanup storage IO: %v", result.err)
		}

		unblock()
		if err := awaitAuthOperation(t, cleanup); err == nil || !strings.Contains(err.Error(), "invalid authorization code") {
			t.Fatalf("unknown code result = %v; want invalid authorization code", err)
		}
	})
}

func TestCreateAuthCodeReleasesLockDuringStoragePut(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var blockPuts atomic.Bool
	var enteredOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)

	state := &authCodeTestState{}
	state.apply = func(changes ...storage.Change) error {
		for _, change := range changes {
			if change.Value != nil && blockPuts.Load() {
				enteredOnce.Do(func() {
					close(entered)
					<-release
				})
			}
		}
		return nil
	}
	s := newAuthCodeTestServer(state)
	existingCode := createTestAuthCode(t, s)

	blockPuts.Store(true)
	created := make(chan error, 1)
	go func() {
		_, err := s.CreateAuthCode("client", "https://client.example/cb", "user", "session", testAuthCodeChallenge())
		created <- err
	}()
	awaitAuthOperation(t, entered)

	exchange := exchangeAuthCodeAsync(s, existingCode)
	if result := awaitAuthOperation(t, exchange); result.err != nil || result.token == "" {
		t.Fatalf("exchange blocked by auth code storage write: %v", result.err)
	}

	unblock()
	if err := awaitAuthOperation(t, created); err != nil {
		t.Fatalf("blocked auth code creation failed: %v", err)
	}
	blockPuts.Store(false)
}

func TestAuthCodeStorageFailuresKeepOneTimeSemantics(t *testing.T) {
	t.Run("delete", func(t *testing.T) {
		var failDeletes atomic.Bool
		state := &authCodeTestState{}
		state.apply = func(changes ...storage.Change) error {
			if failDeletes.Load() {
				for _, change := range changes {
					if change.Value == nil {
						return errors.New("delete failed")
					}
				}
			}
			return nil
		}
		s := newAuthCodeTestServer(state)
		code := createTestAuthCode(t, s)
		failDeletes.Store(true)

		if _, err := s.ExchangeCode(testTokenRequest(code)); err == nil {
			t.Fatal("exchange succeeded despite storage delete failure")
		}
		if _, exists := s.authCodes.Lookup(code); exists {
			t.Fatal("failed delete left authorization code reusable in memory")
		}
		failDeletes.Store(false)
		if _, err := s.ExchangeCode(testTokenRequest(code)); err == nil {
			t.Fatal("authorization code reused after failed delete")
		}
	})

	t.Run("put", func(t *testing.T) {
		state := &authCodeTestState{}
		state.apply = func(changes ...storage.Change) error {
			for _, change := range changes {
				if change.Value != nil {
					return errors.New("put failed")
				}
			}
			return nil
		}
		s := newAuthCodeTestServer(state)
		if code, err := s.CreateAuthCode("client", "https://client.example/cb", "user", "session", testAuthCodeChallenge()); err == nil || code != "" {
			t.Fatalf("failed create returned code %q, %v", code, err)
		}
		if s.authCodes.Len() != 0 {
			t.Fatal("failed storage write left reserved authorization code")
		}
	})
}
