package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zerodha/kite-mcp-server/internal/audit"
)

func TestConfiguredLoggerSupportsStructuredAuditJSON(t *testing.T) {
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "info")
	var output bytes.Buffer
	audit.Record(configuredLogger(&output), "user_login_success", audit.Actor{UserID: "AB1234"}, "flow", "oauth")
	var record map[string]any
	require.NoError(t, json.Unmarshal(output.Bytes(), &record))
	require.Equal(t, true, record["audit"])
	require.Equal(t, "user_login_success", record["event"])
	require.Equal(t, "AB1234", record["user_id"])
}

func TestConfiguredLoggerPreservesTextDefault(t *testing.T) {
	t.Setenv("LOG_FORMAT", "")
	t.Setenv("LOG_LEVEL", "info")
	var output bytes.Buffer
	configuredLogger(&output).Info("Ready", "version", "test")
	require.Contains(t, output.String(), "version=test")
	require.False(t, strings.HasPrefix(output.String(), "{"))
}

// LOG_LEVEL=warn and error drop every audit event, so the server has to say so at startup.
func TestAuditSuppressionIsAnnouncedAtWarn(t *testing.T) {
	t.Setenv("LOG_FORMAT", "")
	t.Setenv("LOG_LEVEL", "warn")
	var output bytes.Buffer
	warnIfAuditSuppressed(configuredLogger(&output))
	require.Contains(t, output.String(), "Audit events are suppressed by LOG_LEVEL")
	require.Contains(t, output.String(), "level=WARN")
}

func TestAuditSuppressionIsAnnouncedAtError(t *testing.T) {
	t.Setenv("LOG_FORMAT", "")
	t.Setenv("LOG_LEVEL", "error")
	var output bytes.Buffer
	warnIfAuditSuppressed(configuredLogger(&output))
	require.Contains(t, output.String(), "Audit events are suppressed by LOG_LEVEL")
	require.Contains(t, output.String(), "level=ERROR")
}

func TestAuditSuppressionIsNotAnnouncedAtInfoOrBelow(t *testing.T) {
	for _, level := range []string{"", "debug", "info"} {
		t.Setenv("LOG_FORMAT", "")
		t.Setenv("LOG_LEVEL", level)
		var output bytes.Buffer
		warnIfAuditSuppressed(configuredLogger(&output))
		require.Empty(t, output.String(), "LOG_LEVEL=%q", level)
	}
}

func TestAuditSuppressionIsAnnouncedInJSONFormat(t *testing.T) {
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "warn")
	var output bytes.Buffer
	warnIfAuditSuppressed(configuredLogger(&output))
	var record map[string]any
	require.NoError(t, json.Unmarshal(output.Bytes(), &record))
	require.Equal(t, "Audit events are suppressed by LOG_LEVEL", record["msg"])
}
