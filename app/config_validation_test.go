package app

import (
	"strings"
	"testing"
)

// loadConfigWithEnv builds an App from env (NewApp reads env at construct)
// and runs LoadConfig. Keys are always valid so failures isolate the
// variable under test.
func loadConfigWithEnv(t *testing.T, env map[string]string) error {
	t.Helper()
	for k, v := range map[string]string{
		"KITE_API_KEY":    "test_key",
		"KITE_API_SECRET": "test_secret",
		"JWT_SECRET":      strings.Repeat("s", 32),
		"APP_PORT":        "18080",
		"APP_HOST":        "localhost",
		"OAUTH_ISSUER":    "http://localhost:18080",
	} {
		t.Setenv(k, v)
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	return NewApp(testLogger()).LoadConfig()
}

func TestLoadConfig_ValidatesAppPort(t *testing.T) {
	for _, port := range []string{"0", "abc", "99999", "-1"} {
		err := loadConfigWithEnv(t, map[string]string{"APP_PORT": port})
		if err == nil || !strings.Contains(err.Error(), "APP_PORT") {
			t.Errorf("APP_PORT=%q: expected APP_PORT error, got %v", port, err)
		}
	}
	if err := loadConfigWithEnv(t, map[string]string{"APP_PORT": "8080"}); err != nil {
		t.Errorf("APP_PORT=8080: unexpected error %v", err)
	}
}

func TestLoadConfig_RejectsWhitespaceJWTSecret(t *testing.T) {
	err := loadConfigWithEnv(t, map[string]string{"JWT_SECRET": strings.Repeat(" ", 32)})
	if err == nil || !strings.Contains(err.Error(), "JWT_SECRET") {
		t.Errorf("expected JWT_SECRET error for whitespace secret, got %v", err)
	}
}

func TestLoadConfig_ValidatesKiteBaseURI(t *testing.T) {
	for _, uri := range []string{"http://api.kite.trade", "://bad", "https://user:pass@api.kite.trade"} {
		err := loadConfigWithEnv(t, map[string]string{"KITE_TRADE_API_BASE_URI": uri})
		if err == nil || !strings.Contains(err.Error(), "KITE_TRADE_API_BASE_URI") {
			t.Errorf("KITE_TRADE_API_BASE_URI=%q: expected validation error, got %v", uri, err)
		}
	}
	for _, uri := range []string{"https://api.kite.trade", "http://localhost:9999", "http://127.0.0.1:9999"} {
		if err := loadConfigWithEnv(t, map[string]string{"KITE_TRADE_API_BASE_URI": uri}); err != nil {
			t.Errorf("KITE_TRADE_API_BASE_URI=%q: unexpected error %v", uri, err)
		}
	}
}

func TestLoadConfig_ValidatesAdminSecretPath(t *testing.T) {
	for _, p := range []string{"/secret", "secret/", "a/b", "a?b", "a#b", "..", "a..b", " secret"} {
		err := loadConfigWithEnv(t, map[string]string{"ADMIN_ENDPOINT_SECRET_PATH": p})
		if err == nil || !strings.Contains(err.Error(), "ADMIN_ENDPOINT_SECRET_PATH") {
			t.Errorf("ADMIN_ENDPOINT_SECRET_PATH=%q: expected validation error, got %v", p, err)
		}
	}
	if err := loadConfigWithEnv(t, map[string]string{"ADMIN_ENDPOINT_SECRET_PATH": "s3cr3t-value_1"}); err != nil {
		t.Errorf("valid admin secret path rejected: %v", err)
	}
}
